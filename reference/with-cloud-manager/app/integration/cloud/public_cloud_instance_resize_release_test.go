package cloudtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func verifyFixtureInstanceResizeRelease(t *testing.T, server *httptest.Server, f *instanceResizeFixture, op operations.Operation) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	receiptSource, powerState, apiVersion := "native", "stopped", "v1"
	if op.OutcomeReason == operations.InstanceTypeObservedFromAudit {
		receiptSource = "audit"
	}
	switch f.vendor {
	case provider.TencentCVM:
		powerState, apiVersion = "running", "2017-03-12"
	case provider.AlibabaECS:
		apiVersion = "2014-05-26"
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	encode := func(data any) []byte {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	digest := func(data []byte) string {
		sum := sha256.Sum256(data)
		return hex.EncodeToString(sum[:])
	}
	artifact := func(name string, data []byte) map[string]string {
		write(name, data)
		return map[string]string{"path": name, "sha256": digest(data)}
	}
	const caseName = "resize-proof"
	change := map[string]string{"current_type": f.original, "target_type": f.target, "receipt_source": receiptSource}
	casePolicy := map[string]any{
		"name": caseName, "provider": f.vendor, "account": op.Account, "region": op.Region, "action": op.Action,
		"expected_status": "succeeded", "provider_api_version": apiVersion, "instance_resize": change,
		"target": map[string]string{"resource_kind": "instance", "asset_id": op.AssetID},
	}
	policy := map[string]any{
		"version": 1, "revision": instanceResizeWorkerRevision, "environment": "resize-fixture", "tenant": "tenant", "project": "project",
		"api_base": server.URL, "from": op.CreatedAt.Add(-time.Second), "until": time.Now().UTC(), "reviewer_public_key": hex.EncodeToString(public),
		"require_api_revision": true, "require_worker_revision": true, "cases": []any{casePolicy},
	}
	load := artifact("load.json", []byte(`{"profile":"single-instance"}`))
	rollback := artifact("rollback.json", []byte(`{"procedure":"restore-original-type"}`))
	wrote := f.writeTime.Load()
	if wrote == nil || op.UpdatedAt == nil {
		t.Fatal("fixture did not observe the resize send and terminal commit")
	}
	invoke := func(source, receipt string, attempts int, expectedIssue string) {
		t.Helper()
		change["receipt_source"] = source
		policyBytes := encode(policy)
		policyDigest := digest(policyBytes)
		policyPath := write("policy.json", policyBytes)
		result := artifact("raw.json", encode(map[string]any{
			"version": 1, "policy_sha256": policyDigest, "case": caseName, "operation_id": op.ID, "provider": f.vendor,
			"account": op.Account, "region": op.Region, "asset_id": op.AssetID, "provider_api_version": apiVersion,
			"current_type": f.original, "target_type": f.target, "receipt_source": source, "power_state": powerState,
			"provider_receipt_sha256": digest([]byte(receipt)), "write_attempts": attempts,
			"requested_at": wrote, "provider_accepted_at": wrote, "observed_at": op.UpdatedAt,
		}))
		if expectedIssue == "" {
			writes := []any{map[string]any{"target_type": f.target, "provider_receipt_sha256": digest([]byte(receipt)),
				"requested_at": wrote, "provider_accepted_at": wrote}}
			trace := map[string]any{
				"version": 1, "policy_sha256": policyDigest, "case": caseName, "operation_id": op.ID, "provider": f.vendor,
				"account": op.Account, "region": op.Region, "asset_id": op.AssetID, "provider_api_version": apiVersion,
				"current_type": f.original, "observed_from": op.CreatedAt, "observed_until": policy["until"],
				"writes": writes,
				"readback": map[string]any{"instance_type": f.target, "power_state": powerState,
					"receipt_source": source, "observed_at": op.UpdatedAt},
			}
			capture := func(policyPath string, traceBytes []byte, issue string) []byte {
				t.Helper()
				var captured bytes.Buffer
				args := []string{"build-resize-evidence", "tenant", "project", "--policy", policyPath, "--case", caseName}
				err := commands.RunOperationsClient(t.Context(), args, server.URL, instanceResizeReviewer, bytes.NewReader(traceBytes), &captured, server.Client().Transport)
				if issue == "" && (err != nil || captured.Len() == 0) || issue != "" &&
					(err == nil || !strings.Contains(err.Error(), issue) || captured.Len() != 0) {
					t.Fatalf("resize capture expected %q: emitted=%t, err=%v", issue, captured.Len() != 0, err)
				}
				if bytes.Contains(captured.Bytes(), []byte(receipt)) {
					t.Fatal("resize evidence exposed the raw provider receipt")
				}
				return captured.Bytes()
			}
			result = artifact("raw.json", capture(policyPath, encode(trace), ""))
			trace["observed_from"] = *op.UpdatedAt
			capture(policyPath, encode(trace), "invalid resize observer trace")
			trace["observed_from"] = op.CreatedAt
			trace["region"] = "unapproved-region"
			capture(policyPath, encode(trace), "invalid resize observer trace")
			trace["region"] = op.Region
			trace["writes"] = []any{writes[0], writes[0]}
			capture(policyPath, encode(trace), "invalid resize observer trace")
			trace["writes"] = writes
			trace["authorization"] = "fixture-secret-observer-field"
			capture(policyPath, encode(trace), "invalid resize observer trace")
			delete(trace, "authorization")
			strict := maps.Clone(policy)
			counterpart := maps.Clone(casePolicy)
			otherSource := "audit"
			if source == "audit" {
				otherSource = "native"
			}
			counterpart["name"] = "resize-counterpart"
			counterpart["instance_resize"] = map[string]string{"current_type": f.original, "target_type": f.target, "receipt_source": otherSource}
			counterpart["target"] = map[string]string{"resource_kind": "instance", "asset_id": "separate-fixture-instance"}
			strict["require_rollout_coverage"], strict["cases"] = true, []any{casePolicy, counterpart}
			strictBytes := encode(strict)
			trace["policy_sha256"] = digest(strictBytes)
			capture(write("strict-policy.json", strictBytes), encode(trace), "")
		}
		caseRecord := map[string]any{
			"name": caseName, "operation_id": op.ID, "asset_id": op.AssetID, "provider_api_version": apiVersion,
			"provider_request_id": op.ProviderRequestID, "load_profile": load, "raw_result": result, "rollback": rollback,
			"failures": map[string]int{"cross_tenant_leaks": 0, "unintended_deletions": 0, "accepted_lost": 0, "duplicate_effects": 0, "stale_writer_success": 0},
		}
		evidence := encode(map[string]any{"version": 1, "policy_sha256": policyDigest, "cases": []any{caseRecord}})
		if expectedIssue == "" {
			var draft bytes.Buffer
			args := []string{"prepare-release-evidence", "tenant", "project", "--policy", policyPath, "--artifacts", dir}
			if err := commands.RunOperationsClient(t.Context(), args, server.URL, instanceResizeReviewer, bytes.NewReader(evidence), &draft, server.Client().Transport); err != nil {
				t.Fatal(err)
			}
			evidence = draft.Bytes()
		}
		args := []string{"verify-release", "tenant", "project", "--policy", policyPath, "--artifacts", dir,
			"--signature", write("evidence.sig", ed25519.Sign(private, evidence))}
		var output bytes.Buffer
		err := commands.RunOperationsClient(t.Context(), args, server.URL, instanceResizeReviewer, bytes.NewReader(evidence), &output, server.Client().Transport)
		var report struct {
			Passed bool
			Cases  []struct{ Issues []string }
		}
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || len(report.Cases) != 1 ||
			report.Passed != (expectedIssue == "") || (err == nil) != report.Passed ||
			(expectedIssue != "" && !slices.Equal(report.Cases[0].Issues, []string{expectedIssue})) {
			t.Fatalf("resize release expected %q: report=%s decode=%v err=%v", expectedIssue, output.String(), decodeErr, err)
		}
	}
	invoke(receiptSource, op.ProviderRequestID, int(f.sends.Load()), "")
	invoke(receiptSource, op.ProviderRequestID, 2, "instance_resize_provider_result_mismatch")
	invoke(receiptSource, "unrelated-receipt", int(f.sends.Load()), "instance_resize_provider_result_mismatch")
	other := "audit"
	if receiptSource == "audit" {
		other = "native"
	}
	invoke(other, op.ProviderRequestID, int(f.sends.Load()), "instance_resize_receipt_source_unverified")
	if f.sends.Load() != 1 {
		t.Fatal("reading resize evidence dispatched another provider write")
	}
}
