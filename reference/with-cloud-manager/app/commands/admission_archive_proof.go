package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/operations"
)

var (
	errInvalidAdmissionReview = errors.New("invalid operation recovery review")
	errDuplicateReview        = errors.New("operation recovery review contains a duplicate operation ID")
	errReviewMissingOutcome   = errors.New("an archived admission has no reviewed outcome")
	errReviewMissingAdmission = errors.New("a reviewed operation has no archived admission at the recovery cutoff")
	errReviewScopeMismatch    = errors.New("reviewed operation scope differs from the archived admission")
	errDraftTooLarge          = errors.New("operation recovery draft exceeds the verifier size limit")
	errReviewClientCoverage   = errors.New("independent client report does not establish admission coverage")
	errReviewClientMismatch   = errors.New("client receipt differs from or is missing in the durable admission archive")
)

type admissionReview struct {
	Version                       int                       `json:"version"`
	Generation                    int64                     `json:"generation"`
	FreezeEvidence                string                    `json:"freeze_evidence_ref"`
	Evidence                      string                    `json:"evidence_ref"`
	CutoffAt                      time.Time                 `json:"cutoff_at"`
	CoverageFrom                  time.Time                 `json:"coverage_from"`
	Outcomes                      []reviewedOutcome         `json:"outcomes"`
	RequireArchiveResourceBinding bool                      `json:"require_archive_resource_binding,omitempty"`
	ClientReports                 json.RawMessage           `json:"client_reports,omitempty"`
	Reconciliations               []admissionReviewReadback `json:"reconciliations,omitempty"`
}

type reviewedOutcome struct {
	OperationID       string  `json:"operation_id"`
	Tenant            string  `json:"tenant"`
	Project           string  `json:"project"`
	Status            string  `json:"status"`
	ProviderRequestID *string `json:"provider_request_id,omitempty"`
}

type reviewedClientReceipt struct {
	from, until   time.Time
	digest        string
	readBackAsset *string
}

func (r reviewedClientReceipt) matches(receipt delivery.ArchivedAdmission) bool {
	if receipt.ConfirmedAt == nil || receipt.AssetID == nil || receipt.AcceptedAt.Before(r.from) || !receipt.AcceptedAt.Before(r.until) {
		return false
	}
	if r.readBackAsset != nil {
		return matchesRecoveryClientReceipt(r.digest, receipt, *r.readBackAsset)
	}
	return archivedOperationReceipt(receipt.AdmissionEvent).digest() == r.digest
}

func RunAdmissionArchiveProof(ctx context.Context, archive delivery.AdmissionArchive, source string, input io.Reader, out io.Writer) error {
	review, err := readAdmissionReview(input)
	if err != nil {
		return err
	}
	proof := operations.RecoveryProof{Version: operations.RecoveryProofResourceKindVersion, Generation: review.Generation, FreezeEvidence: review.FreezeEvidence,
		Evidence: review.Evidence, CutoffAt: review.CutoffAt.UTC(), CoverageFrom: review.CoverageFrom.UTC(),
		ExpectedOperations: []operations.RecoveryAdmission{}, RequireArchiveResourceBinding: review.RequireArchiveResourceBinding}
	if review.RequireArchiveResourceBinding {
		proof.Version = operations.RecoveryProofVersion
	}
	if proof.Validate() != nil {
		return errInvalidAdmissionReview
	}
	outcomes := make(map[string]reviewedOutcome, len(review.Outcomes))
	ids := make([]string, 0, len(review.Outcomes))
	for _, item := range review.Outcomes {
		if item.OperationID == "" || item.Tenant == "" || item.Project == "" || (item.Status != "succeeded" && item.Status != "failed") {
			return errInvalidAdmissionReview
		}
		if _, duplicate := outcomes[item.OperationID]; duplicate {
			return errDuplicateReview
		}
		outcomes[item.OperationID] = item
		ids = append(ids, item.OperationID)
	}
	clientReceipts, reportDigests, err := readReviewedClientReceipts(review.ClientReports, review.CutoffAt, outcomes)
	if err != nil {
		return err
	}
	reconciliations, reconciliationDigests, err := readReviewedReconciliations(review.Reconciliations, review.CutoffAt, outcomes)
	if err != nil {
		return err
	}
	for id, readBack := range reconciliations {
		if _, duplicate := clientReceipts[id]; duplicate {
			return errReviewClientCoverage
		}
		if clientReceipts == nil {
			clientReceipts = make(map[string]reviewedClientReceipt, len(reconciliations))
		}
		clientReceipts[id] = readBack
	}
	receipts, err := archive.ExportForReview(ctx, source, proof.CoverageFrom, proof.CutoffAt, ids)
	if errors.Is(err, delivery.ErrArchiveWindow) || errors.Is(err, delivery.ErrArchiveLimit) || errors.Is(err, delivery.ErrArchiveConflict) {
		return err
	}
	if err != nil {
		return errors.New("operation admission archive is unavailable")
	}
	for _, receipt := range receipts.Receipts {
		outcome, ok := outcomes[receipt.OperationID]
		if !ok {
			return fmt.Errorf("%w: %s", errReviewMissingOutcome, receipt.OperationID)
		}
		if receipt.Tenant != outcome.Tenant || receipt.Project != outcome.Project {
			return fmt.Errorf("%w: %s", errReviewScopeMismatch, receipt.OperationID)
		}
		client, hasClient := clientReceipts[receipt.OperationID]
		if hasClient && !client.matches(receipt) {
			return fmt.Errorf("%w: %s", errReviewClientMismatch, receipt.OperationID)
		}
		if receipt.AssetID != nil {
			proof.Version = operations.RecoveryProofVersion
		}
		asset := receipt.AssetID
		if client.readBackAsset != nil {
			asset = client.readBackAsset
		}
		proof.ExpectedOperations = append(proof.ExpectedOperations, operations.RecoveryAdmission{
			ID: receipt.OperationID, Tenant: receipt.Tenant, Project: receipt.Project, Account: receipt.Account,
			Region: receipt.Region, ResourceKind: receipt.ResourceKind, Action: receipt.Action, AcceptedAt: receipt.AcceptedAt.UTC(),
			Status: outcome.Status, ProviderRequestID: outcome.ProviderRequestID, AssetID: asset, VolumeID: receipt.VolumeID,
		})
		delete(outcomes, receipt.OperationID)
	}
	if len(outcomes) != 0 {
		for _, id := range ids {
			if _, missing := outcomes[id]; !missing {
				continue
			}
			if _, observed := clientReceipts[id]; observed {
				return fmt.Errorf("%w: %s", errReviewClientMismatch, id)
			}
		}
		return errReviewMissingAdmission
	}
	proof.ClientReportSHA256 = reportDigests
	if len(reconciliationDigests) > 0 {
		proof.Version = operations.RecoveryProofReconciliationVersion
		proof.AdmissionReconciliationSHA256 = reconciliationDigests
	}
	if proof.Validate() != nil {
		return errInvalidAdmissionReview
	}
	encoded, err := json.Marshal(proof)
	if err != nil {
		return err
	}
	if len(encoded) >= maxReleaseArtifact {
		return errDraftTooLarge
	}
	_, err = out.Write(append(encoded, '\n'))
	return err
}

func readReviewedClientReceipts(raw json.RawMessage, cutoff time.Time, outcomes map[string]reviewedOutcome) (map[string]reviewedClientReceipt, []string, error) {
	if len(raw) == 0 {
		return nil, nil, nil
	}
	var reports []json.RawMessage
	if err := json.Unmarshal(raw, &reports); err != nil || len(reports) == 0 || len(reports) > len(outcomes) {
		return nil, nil, errReviewClientCoverage
	}
	receipts := make(map[string]reviewedClientReceipt)
	digests := make([]string, 0, len(reports))
	for _, item := range reports {
		report, digest, err := readClientAdmissionReport(bytes.NewReader(item), cutoff)
		if err != nil || report.Interrupted {
			return nil, nil, errReviewClientCoverage
		}
		audit := admissionArchiveAudit{CutoffAt: cutoff}
		observed, _, err := audit.collect(report)
		if err != nil || len(observed) == 0 || audit.Counts.Uncertain != 0 {
			return nil, nil, errReviewClientCoverage
		}
		for _, operation := range observed {
			outcome, reviewed := outcomes[operation.id]
			_, duplicate := receipts[operation.id]
			if !reviewed || duplicate || operation.clientDigest == "" || outcome.Tenant != report.Tenant || outcome.Project != report.Project {
				return nil, nil, fmt.Errorf("%w: %s", errReviewClientCoverage, operation.id)
			}
			receipts[operation.id] = reviewedClientReceipt{from: report.From, until: report.Until, digest: operation.clientDigest}
		}
		digests = append(digests, digest)
	}
	slices.Sort(digests)
	return receipts, digests, nil
}

func readAdmissionReview(input io.Reader) (admissionReview, error) {
	var review admissionReview
	if input == nil {
		return review, errInvalidAdmissionReview
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxReleaseArtifact+1))
	if err != nil || len(raw) > maxReleaseArtifact || !models.DecodeUniqueJSONObject(raw, &review, true) || review.Version != 1 ||
		review.Outcomes == nil || len(review.Outcomes) > operations.MaxRecoveryProofOperations {
		return admissionReview{}, errInvalidAdmissionReview
	}
	return review, nil
}
