package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

func runPrepareReleaseEvidence(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper,
) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations prepare-release-evidence", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	archivePath := flags.String("artifacts", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || *archivePath == "" {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	policyBytes, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, _, err := readOperationReleasePolicy(policyBytes, base, args[0], args[1])
	if err != nil {
		return err
	}
	draft, err := readReleaseEvidenceSelection(input, policy, releaseSHA256(policyBytes))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open operation release archive")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	if err := prepareReleaseCapacityArchive(ctx, archive, draft.Capacity); err != nil {
		return err
	}
	if err := prepareReleaseEvidenceCases(ctx, base, policy, &draft, archive, token, transport); err != nil {
		return err
	}
	records, err := validateOperationEvidence(draft, policy)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(draft)
	if err != nil || len(payload)+1 > maxReleaseEvidence {
		return errors.New("prepared operation release evidence exceeds output bounds")
	}
	payload = append(payload, '\n')
	report, err := evaluateOperationRelease(ctx, base, policy, draft, records, archive, releaseSHA256(payload), token, transport)
	if err != nil {
		return err
	}
	if !report.Passed {
		return releaseEvidenceSelectionFailure(report)
	}
	if n, err := output.Write(payload); err != nil {
		return err
	} else if n != len(payload) {
		return io.ErrShortWrite
	}
	return nil
}

func readReleaseEvidenceSelection(input io.Reader, policy operationReleasePolicy, digest string) (signedOperationEvidence, error) {
	var draft signedOperationEvidence
	invalid := errors.New("operation release evidence selection does not match the approved policy")
	if input == nil {
		return draft, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(raw) == 0 || len(raw) > maxReleaseEvidence || !models.DecodeUniqueJSONObject(raw, &draft, true) ||
		(draft.PolicySHA256 != "" && draft.PolicySHA256 != digest) || !operationEvidenceMatchesPolicy(draft, policy, true) {
		return draft, invalid
	}
	draft.PolicySHA256 = digest
	byName, seenOperations := make(map[string]operationEvidenceRecord, len(draft.Cases)), make(map[string]bool, len(draft.Cases))
	for _, record := range draft.Cases {
		if _, exists := byName[record.Name]; exists || seenOperations[record.Operation] || !releaseIdentifier(record.Operation) {
			return draft, invalid
		}
		byName[record.Name], seenOperations[record.Operation] = record, true
	}
	for i, c := range policy.Cases {
		record, found := byName[c.Name]
		if !found || !releaseIdentifier(record.ProviderAPIVersion) || (c.ProviderAPIVersion != "" && record.ProviderAPIVersion != c.ProviderAPIVersion) {
			return draft, invalid
		}
		draft.Cases[i] = record
	}
	return draft, nil
}

func prepareReleaseCapacityArchive(ctx context.Context, archive releaseArchive, draft *releaseCapacityArchive) error {
	if draft == nil {
		return nil
	}
	for _, file := range draft.artifacts() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !prepareReleaseArtifact(archive, file.ref) {
			return fmt.Errorf("release evidence selection capacity: %s_unverified", file.role)
		}
	}
	return nil
}

func prepareReleaseArtifact(archive releaseArchive, ref *releaseArtifact) bool {
	if !validReleaseArtifactPath(ref.Path) {
		return false
	}
	digest := archive.digest(ref.Path)
	if digest == "" || (ref.SHA256 != "" && ref.SHA256 != digest) {
		return false
	}
	ref.SHA256 = digest
	return true
}

func prepareReleaseEvidenceCases(ctx context.Context, base *url.URL, policy operationReleasePolicy, draft *signedOperationEvidence,
	archive releaseArchive, token string, transport http.RoundTripper,
) error {
	if err := prepareRedfishHandoffArchives(archive, draft.RedfishHandoffs); err != nil {
		return err
	}
	if err := prepareRedfishDeliveryArchives(archive, draft.RedfishEventDeliveries); err != nil {
		return err
	}
	for i := range draft.Cases {
		record := &draft.Cases[i]
		for _, file := range releaseCaseArtifacts(record) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !prepareReleaseArtifact(archive, file.ref) {
				return fmt.Errorf("release evidence selection case %q: %s_unverified", record.Name, file.role)
			}
		}
		if !record.valid() {
			return fmt.Errorf("release evidence selection case %q is invalid", record.Name)
		}
	}
	if !distinctReleaseCaseArtifacts(draft.Cases) {
		return errors.New("operation release evidence selection reuses artifacts across incompatible cases or roles")
	}
	if !validRedfishHandoffArchives(policy, *draft) {
		return errors.New("invalid redfish handoff archive or approved policy digest")
	}
	if policy.RequireAPIRevision {
		if transport == nil {
			transport = http.DefaultTransport
		}
		transport = &releaseRevisionTransport{next: transport, expected: policy.Revision}
	}
	project := operationReleaseProject(base, policy)
	for i := range draft.Cases {
		record, c := &draft.Cases[i], policy.Cases[i]
		var op operations.Operation
		target := project.JoinPath("operations", url.PathEscape(record.Operation))
		if !readReleaseAPI(ctx, target, token, transport, &op) || op.ID != record.Operation || op.Action != c.Action ||
			op.Account != c.Account || op.Region != c.Region || op.Status != c.ExpectedStatus ||
			(record.AssetID != "" && record.AssetID != op.AssetID) || (record.ProviderRequestID != "" && record.ProviderRequestID != op.ProviderRequestID) {
			return fmt.Errorf("release evidence selection case %q: operation_unverified", c.Name)
		}
		record.AssetID, record.ProviderRequestID = op.AssetID, op.ProviderRequestID
	}
	return nil
}

func releaseEvidenceSelectionFailure(report operationReleaseReport) error {
	for _, c := range report.Cases {
		if len(c.Issues) != 0 {
			return fmt.Errorf("release evidence selection case %q: %s", c.Case.Name, c.Issues[0])
		}
		if c.WorkloadRestore != nil && !c.WorkloadRestore.Passed {
			return fmt.Errorf("release evidence selection case %q: %s", c.Case.Name, c.WorkloadRestore.Issue)
		}
	}
	for _, group := range report.InstanceLifecycles {
		if !group.Passed {
			return fmt.Errorf("release evidence selection lifecycle %q: %s", group.Name, group.Issue)
		}
	}
	for _, group := range report.NodeMaintenance {
		if !group.Passed {
			return fmt.Errorf("release evidence selection node maintenance %q, case %q: %s", group.Name, group.FailedCase, group.Issue)
		}
	}
	for _, group := range report.RedfishHandoffs {
		if !group.Passed {
			return fmt.Errorf("release evidence selection redfish handoff %q: %s", group.Name, group.Issue)
		}
	}
	for _, result := range report.RedfishEventDeliveries {
		if !result.Passed {
			return fmt.Errorf("release evidence selection redfish event delivery %q: %s", result.Name, result.Issue)
		}
	}
	if result := report.ProjectIsolation; result != nil && !result.Passed {
		return fmt.Errorf("release evidence selection: %s", result.Issue)
	}
	if result := report.Capacity; result != nil && len(result.Issues) > 0 {
		return fmt.Errorf("release evidence selection capacity: %s", result.Issues[0])
	}
	for _, result := range report.Recovery {
		if len(result.Issues) > 0 {
			return fmt.Errorf("release evidence selection recovery %q: %s", result.Name, result.Issues[0])
		}
	}
	for _, result := range report.CloudPreflight {
		if !result.Passed {
			return fmt.Errorf("release evidence selection cloud preflight %q: %s", result.Name, result.Issue)
		}
	}
	if report.PreflightBindingSnapshotIssue != "" {
		return fmt.Errorf("release evidence selection cloud preflight: %s", report.PreflightBindingSnapshotIssue)
	}
	if result := report.InventoryPreservation; result != nil && !result.Passed {
		return fmt.Errorf("release evidence selection: %s", result.Issue)
	}
	if result := report.BillingClose; result != nil && !result.Passed {
		return fmt.Errorf("release evidence selection: %s", result.Issue)
	}
	if report.RolloutSnapshotIssue != "" {
		return fmt.Errorf("release evidence selection rollout: %s", report.RolloutSnapshotIssue)
	}
	if result := report.RolloutCoverage; result != nil && len(result.Issues) > 0 {
		return fmt.Errorf("release evidence selection rollout: %s", result.Issues[0].Code)
	}
	if report.APIRevisionVerified != nil && !*report.APIRevisionVerified {
		return errors.New("release evidence selection: api_revision_unverified")
	}
	return errors.New("operation release evidence selection did not pass")
}
