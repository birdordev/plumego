package commands

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

type instanceResizeObserverTrace struct {
	PolicySHA256       string                `json:"policy_sha256"`
	Case               string                `json:"case"`
	Operation          string                `json:"operation_id"`
	Provider           string                `json:"provider"`
	Account            string                `json:"account"`
	Region             string                `json:"region"`
	Asset              string                `json:"asset_id"`
	ProviderAPIVersion string                `json:"provider_api_version"`
	CurrentType        string                `json:"current_type"`
	ObservedFrom       time.Time             `json:"observed_from"`
	ObservedUntil      time.Time             `json:"observed_until"`
	Writes             []instanceResizeWrite `json:"writes"`
	Readback           instanceResizeRead    `json:"readback"`
	Version            int                   `json:"version"`
}

type instanceResizeWrite struct {
	TargetType    string    `json:"target_type"`
	ReceiptSHA256 string    `json:"provider_receipt_sha256"`
	RequestedAt   time.Time `json:"requested_at"`
	AcceptedAt    time.Time `json:"provider_accepted_at"`
}

type instanceResizeRead struct {
	Type          string    `json:"instance_type"`
	State         string    `json:"power_state"`
	ReceiptSource string    `json:"receipt_source"`
	At            time.Time `json:"observed_at"`
}

func (t instanceResizeObserverTrace) result(digest string, policy operationReleasePolicy, c operationReleaseCase) (releaseInstanceResizeResult, bool) {
	var result releaseInstanceResizeResult
	resize := c.InstanceResize
	if t.Version != 1 || t.PolicySHA256 != digest || t.Case != c.Name || !releaseIdentifier(t.Operation) ||
		t.Provider != c.Provider || t.Account != c.Account || t.Region != c.Region || t.Asset != c.Target.AssetID ||
		t.ProviderAPIVersion != c.ProviderAPIVersion || t.CurrentType != resize.CurrentType ||
		t.ObservedFrom.Before(policy.From) || t.ObservedUntil.After(policy.Until) || !t.ObservedFrom.Before(t.ObservedUntil) || len(t.Writes) != 1 {
		return result, false
	}
	write := t.Writes[0]
	if !validReleaseHex(write.ReceiptSHA256, sha256.Size) || write.TargetType != resize.TargetType ||
		t.Readback.Type != write.TargetType || t.Readback.ReceiptSource != resize.ReceiptSource ||
		write.RequestedAt.Before(t.ObservedFrom) || write.AcceptedAt.Before(write.RequestedAt) ||
		t.Readback.At.Before(write.AcceptedAt) || t.Readback.At.After(t.ObservedUntil) {
		return result, false
	}
	return releaseInstanceResizeResult{Version: 1, PolicySHA256: digest, Case: c.Name, Operation: t.Operation,
		Provider: t.Provider, Account: t.Account, Region: t.Region, AssetID: t.Asset, ProviderAPIVersion: t.ProviderAPIVersion,
		CurrentType: t.CurrentType, TargetType: t.Readback.Type, ReceiptSource: t.Readback.ReceiptSource, ReceiptSHA256: write.ReceiptSHA256,
		PowerState: t.Readback.State, RequestedAt: write.RequestedAt.UTC(), AcceptedAt: write.AcceptedAt.UTC(),
		ObservedAt: t.Readback.At.UTC(), WriteAttempts: len(t.Writes)}, true
}

func runInstanceResizeEvidenceBuild(ctx context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) error {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations build-resize-evidence", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	caseName := flags.String("case", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || !releaseIdentifier(*caseName) {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	data, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, _, err := readOperationReleasePolicy(data, base, args[0], args[1])
	if err != nil {
		return err
	}
	index := slices.IndexFunc(policy.Cases, func(c operationReleaseCase) bool { return c.Name == *caseName })
	if index < 0 || policy.Cases[index].InstanceResize == nil {
		return errors.New("release case has no approved instance resize evidence")
	}
	if input == nil {
		return errors.New("resize observer trace is required on standard input")
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxReleaseInstanceResizeResult+1))
	if err != nil || len(raw) > maxReleaseInstanceResizeResult {
		return errors.New("cannot read bounded resize observer trace")
	}
	var trace instanceResizeObserverTrace
	if !models.DecodeUniqueJSONObject(raw, &trace, true) {
		return errors.New("invalid resize observer trace or scope")
	}
	digest, c := releaseSHA256(data), policy.Cases[index]
	result, ok := trace.result(digest, policy, c)
	if !ok {
		return errors.New("invalid resize observer trace or scope")
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	revision := &releaseRevisionTransport{next: transport, expected: policy.Revision}
	project := operationReleaseProject(base, policy)
	target := project.JoinPath("operations", url.PathEscape(trace.Operation))
	var op operations.Operation
	if !readReleaseAPI(ctx, target, token, revision, &op) {
		return errors.New("resize evidence could not read the approved operation and API revision")
	}
	entry := operationEvidenceRecord{Operation: trace.Operation, AssetID: trace.Asset, ProviderRequestID: op.ProviderRequestID}
	verified, issue := verifyReadReleaseOperation(ctx, target, policy, c, entry, op, token, revision)
	if !revision.verified() {
		return errors.New("resize evidence API revision was not verified")
	}
	if issue != "" {
		return errors.New("resize evidence ledger verification failed: " + issue)
	}
	if issue := result.issue(digest, c, verified); issue != "" {
		return errors.New("resize evidence does not match the verified operation: " + issue)
	}
	if trace.ObservedFrom.After(verified.dispatchEvent.RecordedAt) || trace.ObservedUntil.Before(verified.terminalEvent.RecordedAt) {
		return errors.New("resize observer trace does not cover dispatch through settlement")
	}
	if policy.RequireRolloutCoverage && !verifyResizeEvidenceRollout(ctx, project, policy, c, verified, token, revision) {
		return errors.New("resize evidence rollout scope or current revisions were not verified")
	}
	return json.NewEncoder(output).Encode(result)
}

func verifyResizeEvidenceRollout(ctx context.Context, project *url.URL, policy operationReleasePolicy, c operationReleaseCase,
	verified releaseVerifiedOperation, token string, revision *releaseRevisionTransport) bool {
	snapshot, issue := readLifecycleProgressSnapshot(ctx, project, policy, token, revision)
	if issue != "" || verified.binding == nil || snapshot.AsOf.Before(verified.terminalEvent.RecordedAt) ||
		(!snapshot.Recovery.ThawedAt.IsZero() && !verified.dispatchEvent.RecordedAt.After(snapshot.Recovery.ThawedAt)) {
		return false
	}
	account := lifecycleProgressAccount(snapshot, c)
	return account != nil && account.Version() == verified.binding.Destination &&
		slices.Contains(account.Rules, operations.RolloutRule{Region: c.Region, Action: c.Action})
}
