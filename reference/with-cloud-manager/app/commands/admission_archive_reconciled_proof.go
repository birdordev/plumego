package commands

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

var errReviewReconciliation = errors.New("admission reconciliation does not establish reviewed operation coverage")

type admissionReviewReadback struct {
	Workload       string `json:"workload"`
	ClientReport   string `json:"client_report"`
	Reconciliation string `json:"reconciliation"`
}

type verifiedAdmissionReadback struct {
	client operationAdmissionReport
	result admissionReconciliation
}

func readReviewedReconciliations(items []admissionReviewReadback, cutoff time.Time, outcomes map[string]reviewedOutcome,
) (map[string]reviewedClientReceipt, []string, error) {
	if len(items) > len(outcomes) {
		return nil, nil, errReviewReconciliation
	}
	receipts := make(map[string]reviewedClientReceipt)
	digests := make([]string, 0, len(items))
	for _, item := range items {
		if err := item.addReceipts(cutoff, outcomes, receipts); err != nil {
			return nil, nil, err
		}
		digests = append(digests, releaseSHA256([]byte(item.Reconciliation)))
	}
	slices.Sort(digests)
	return receipts, digests, nil
}

func (item admissionReviewReadback) addReceipts(cutoff time.Time, outcomes map[string]reviewedOutcome, receipts map[string]reviewedClientReceipt) error {
	evidence, err := item.verify(cutoff)
	if err != nil {
		return err
	}
	return evidence.addReceipts(cutoff, outcomes, receipts)
}

func (item admissionReviewReadback) verify(cutoff time.Time) (verifiedAdmissionReadback, error) {
	client, clientDigest, err := readClientAdmissionReport(strings.NewReader(item.ClientReport), cutoff)
	if err != nil || client.Interrupted {
		return verifiedAdmissionReadback{}, errReviewReconciliation
	}
	base, err := projecthttp.BaseURL(client.APIBase)
	if err != nil {
		return verifiedAdmissionReadback{}, errReviewReconciliation
	}
	workload, workloadDigest, err := readOperationAdmissionManifest(strings.NewReader(item.Workload), base, client.Tenant, client.Project)
	if err != nil {
		return verifiedAdmissionReadback{}, errReviewReconciliation
	}
	var result admissionReconciliation
	if !models.DecodeUniqueJSONObject([]byte(item.Reconciliation), &result, true) || result.Version != 1 ||
		result.Tenant != client.Tenant || result.Project != client.Project || !matchesCapacityBase(result.APIBase, base) ||
		result.ManifestSHA256 != workloadDigest || result.ClientSHA256 != clientDigest || result.SourceInterrupted ||
		(result.ExpectedRevision != "" && !models.ValidBuildRevision(result.ExpectedRevision)) ||
		result.StartedAt.Before(cutoff) || result.FinishedAt.Before(result.StartedAt) || result.FinishedAt.After(time.Now().UTC()) {
		return verifiedAdmissionReadback{}, errReviewReconciliation
	}
	known, expected, err := planAdmissionReconciliation(base, workload, workloadDigest, client, result.StartedAt)
	if err != nil || len(result.Findings) != len(expected) || !validReconciliationFindings(workload, client, result, expected) ||
		flagDuplicateReconciledAdmissions(result.Findings, known) != result.Unresolved {
		return verifiedAdmissionReadback{}, errReviewReconciliation
	}
	return verifiedAdmissionReadback{client: client, result: result}, nil
}

func (e verifiedAdmissionReadback) addReceipts(cutoff time.Time, outcomes map[string]reviewedOutcome, receipts map[string]reviewedClientReceipt) error {
	client := e.client
	add := func(id, digest string, asset *string) bool {
		outcome, reviewed := outcomes[id]
		_, duplicate := receipts[id]
		if !reviewed || duplicate || digest == "" || outcome.Tenant != client.Tenant || outcome.Project != client.Project {
			return false
		}
		receipts[id] = reviewedClientReceipt{from: client.From, until: client.Until, digest: digest, readBackAsset: asset}
		return true
	}
	audit := admissionArchiveAudit{CutoffAt: cutoff}
	observed, _, err := audit.collect(client)
	if err != nil {
		return errReviewReconciliation
	}
	for _, operation := range observed {
		if !add(operation.id, operation.clientDigest, nil) {
			return errReviewReconciliation
		}
	}
	var recovered int
	for _, finding := range e.result.Findings {
		sample := client.Samples[finding.Index-1]
		if sample.SentAt.After(cutoff) {
			continue
		}
		if finding.State != "committed_visible" {
			return errReviewReconciliation
		}
		for _, operation := range finding.Operations {
			if operation.CreatedAt.After(cutoff) || !add(operation.ID, operation.digest(), &operation.AssetID) {
				return errReviewReconciliation
			}
			recovered++
		}
	}
	if recovered == 0 {
		return errReviewReconciliation
	}
	return nil
}

func validReconciliationFindings(workload operationAdmissionManifest, client operationAdmissionReport,
	result admissionReconciliation, expected []admissionReconciliationRow,
) bool {
	for i, finding := range result.Findings {
		planned := expected[i]
		if finding.Index != planned.Index || finding.Case != planned.Case || finding.Original != planned.Original {
			return false
		}
		switch finding.State {
		case "duplicate_receipt", "duplicate_identity", "not_visible", "read_unverified", "receipt_mismatch":
			if finding.BatchID != "" || len(finding.Operations) != 0 || (finding.State == "duplicate_receipt") != (finding.Original == "duplicate_receipt") {
				return false
			}
		case "committed_visible":
			request := workload.Requests[finding.Index-1]
			if finding.Original == "duplicate_receipt" || len(finding.Operations) != len(request.Expected) ||
				(finding.BatchID != "") != (request.Command == "submit-batch") ||
				(finding.BatchID != "" && !models.ValidRequestSegment(finding.BatchID)) {
				return false
			}
			for position, operation := range finding.Operations {
				if !models.ValidRequestSegment(operation.ID) || operation.Status == "" || operation.CreatedAt.Before(client.From) ||
					!operation.CreatedAt.Before(client.Until) || !request.Expected[position].matches(operation.operationAdmissionScope) {
					return false
				}
			}
			if !recoveryReadbackMatchesInput(request, finding.Operations) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func recoveryReadbackMatchesInput(request operationAdmissionRequest, recovered []operationAdmissionReceipt) bool {
	matches := func(input operations.Input, op operationAdmissionReceipt) bool {
		return op.ResourceKind == provider.Instance && op.Account == input.Account && op.Region == input.Region &&
			op.Action == input.Action && op.AssetID == input.AssetID && op.VolumeID == input.VolumeID
	}
	switch request.Command {
	case "submit":
		var input operations.Input
		return len(recovered) == 1 && json.Unmarshal(request.Body, &input) == nil && matches(input, recovered[0])
	case "submit-batch":
		var input operations.BatchInput
		if json.Unmarshal(request.Body, &input) != nil || len(input.Items) != len(recovered) {
			return false
		}
		for position, item := range input.Items {
			if !matches(item.Input, recovered[position]) {
				return false
			}
		}
	}
	return true
}
