package commands

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

const (
	maxReleasePolicy   = 128 << 10
	maxReleaseEvidence = 256 << 10
)

type operationReleaseReport struct {
	From           time.Time                `json:"from"`
	Until          time.Time                `json:"until"`
	Revision       string                   `json:"revision"`
	Environment    string                   `json:"environment"`
	Tenant         string                   `json:"tenant"`
	Project        string                   `json:"project"`
	PolicySHA256   string                   `json:"policy_sha256"`
	EvidenceSHA256 string                   `json:"evidence_sha256"`
	Cases          []operationReleaseResult `json:"cases"`
	Capacity       *releaseCapacityResult   `json:"capacity,omitempty"`
	Version        int                      `json:"version"`
	Passed         bool                     `json:"passed"`
}

type operationReleaseResult struct {
	Case               operationReleaseCase `json:"case"`
	Operation          string               `json:"operation_id"`
	ProviderAPIVersion string               `json:"provider_api_version"`
	Issues             []string             `json:"issues"`
	Passed             bool                 `json:"passed"`
}

func runOperationReleaseGate(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations verify-release", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	archivePath := flags.String("artifacts", "", "")
	signaturePath := flags.String("signature", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || *archivePath == "" || *signaturePath == "" {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	policyBytes, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, key, err := readOperationReleasePolicy(policyBytes, base, args[0], args[1])
	if err != nil {
		return err
	}
	signature, err := readReleaseFile(*signaturePath, ed25519.SignatureSize)
	if err != nil {
		return err
	}
	if input == nil {
		return errors.New("operation release evidence is required on standard input")
	}
	payload, err := io.ReadAll(io.LimitReader(input, maxReleaseEvidence+1))
	if err != nil || len(payload) == 0 || len(payload) > maxReleaseEvidence {
		return errors.New("cannot read bounded operation release evidence")
	}
	policyDigest := releaseSHA256(policyBytes)
	records, capacity, err := readSignedOperationEvidence(payload, signature, key, policyDigest, policy)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open operation release archive")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}

	project := base.JoinPath("v1", "tenants", url.PathEscape(policy.Tenant), "projects", url.PathEscape(policy.Project))
	report := operationReleaseReport{Version: 1, From: policy.From, Until: policy.Until, Revision: policy.Revision,
		Environment: policy.Environment, Tenant: policy.Tenant, Project: policy.Project, PolicySHA256: policyDigest,
		EvidenceSHA256: releaseSHA256(payload), Cases: make([]operationReleaseResult, 0, len(policy.Cases)), Passed: true}
	if capacity != nil {
		report.Capacity = verifyReleaseCapacity(ctx, archive, base, project, policy, *capacity, records, token, transport)
		report.Passed = report.Capacity.Passed
	}
	providerScopes := make(map[[4]string]bool)
	for _, c := range policy.Cases {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry := records[c.Name]
		issues := operationArtifactIssues(entry, archive)
		if len(issues) == 0 {
			ok, checked := providerScopes[c.scope()]
			if !checked {
				ok = releaseScopeObserved(ctx, project, policy, c, token, transport)
				providerScopes[c.scope()] = ok
			}
			if !ok {
				issues = append(issues, "provider_scope_unverified")
			} else if issue := releaseOperationIssue(ctx, project, policy, c, entry, token, transport); issue != "" {
				issues = append(issues, issue)
			}
		}
		report.Cases = append(report.Cases, operationReleaseResult{Case: c, Operation: entry.Operation,
			ProviderAPIVersion: entry.ProviderAPIVersion, Issues: issues, Passed: len(issues) == 0})
		report.Passed = report.Passed && len(issues) == 0
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(report); err != nil {
		return err
	}
	if !report.Passed {
		return errors.New("operation release evidence did not pass")
	}
	return nil
}

func operationArtifactIssues(entry operationEvidenceRecord, archive releaseArchive) []string {
	issues := []string{}
	for _, file := range []struct {
		artifact releaseArtifact
		issue    string
	}{
		{entry.LoadProfile, "load_profile_unverified"},
		{entry.RawResult, "raw_result_unverified"},
		{entry.Rollback, "rollback_unverified"},
	} {
		if !archive.verify(file.artifact) {
			issues = append(issues, file.issue)
		}
	}
	for _, counter := range entry.Failures.counters() {
		if *counter.value != 0 {
			issues = append(issues, counter.name)
		}
	}
	return issues
}

func releaseScopeObserved(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	token string, transport http.RoundTripper) bool {
	cohort := OperationLatencyGateCase{Provider: c.Provider, Account: c.Account, Region: c.Region, Action: c.Action}
	target := cohort.Target(project.JoinPath("operation-latency"), policy.From, policy.Until)
	var snapshot operations.LatencyReport
	if !readReleaseAPI(ctx, target, token, transport, &snapshot) {
		return false
	}
	window := OperationLatencyGateManifest{Tenant: policy.Tenant, Project: policy.Project, From: policy.From, Until: policy.Until}
	return matchesOperationLatencyCase(snapshot, window, cohort) && !snapshot.AsOf.Before(policy.Until) && snapshot.Summary.Accepted > 0
}

func releaseOperationIssue(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	entry operationEvidenceRecord, token string, transport http.RoundTripper) string {
	target := project.JoinPath("operations", url.PathEscape(entry.Operation))
	var op operations.Operation
	if !readReleaseAPI(ctx, target, token, transport, &op) {
		return "operation_unverified"
	}
	if op.ID != entry.Operation || op.Account != c.Account || op.Region != c.Region || op.Action != c.Action ||
		op.Status != c.ExpectedStatus || op.AssetID != entry.AssetID || op.ProviderRequestID != entry.ProviderRequestID ||
		op.CreatedAt.Before(policy.From) || !op.CreatedAt.Before(policy.Until) || op.UpdatedAt == nil ||
		op.UpdatedAt.Before(op.CreatedAt) || op.UpdatedAt.After(policy.Until) {
		return "operation_mismatch"
	}
	if !releaseTerminalEvent(ctx, target.JoinPath("events"), policy.Until, op, token, transport) {
		return "terminal_event_unverified"
	}
	return ""
}

func releaseTerminalEvent(ctx context.Context, target *url.URL, until time.Time, op operations.Operation,
	token string, transport http.RoundTripper) bool {
	var last operations.OperationEvent
	for range 8 {
		target.RawQuery = url.Values{"after": {strconv.FormatInt(last.Sequence, 10)}, "limit": {"100"}}.Encode()
		var page operations.EventPage
		if !readReleaseAPI(ctx, target, token, transport, &page) || len(page.Events) == 0 || len(page.Events) > 100 {
			return false
		}
		for _, event := range page.Events {
			if event.Sequence <= last.Sequence || event.RecordedAt.Before(op.CreatedAt) || event.RecordedAt.After(until) {
				return false
			}
			last = event
		}
		if page.NextAfter != last.Sequence {
			return false
		}
		if !page.HasMore {
			return last.Status == op.Status && !last.RecordedAt.Before(*op.UpdatedAt)
		}
	}
	return false
}

func readReleaseAPI(ctx context.Context, target *url.URL, token string, transport http.RoundTripper, result any) bool {
	var output bytes.Buffer
	plan := projecthttp.Request{Target: target, Method: http.MethodGet, Status: http.StatusOK}
	return projecthttp.Run(ctx, plan, token, nil, &output, transport) == nil && json.Unmarshal(output.Bytes(), result) == nil
}
