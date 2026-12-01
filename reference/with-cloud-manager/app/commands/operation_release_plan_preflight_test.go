package commands

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestCheckReleasePlanPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, batchIssue, scopeIssue string
	}{
		{name: "three-clouds"},
		{name: "target-kind"},
		{name: "missing-kind", scopeIssue: "rollout_preflight_kind_unverified"},
		{name: "different-kind", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "missing-copy-source", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "new-credential", batchIssue: "cloud_preflight_account_bindings_unverified", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "new-binding", batchIssue: "cloud_preflight_account_bindings_unverified", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "older-recovery", batchIssue: "cloud_preflight_recovery_binding_unverified", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "before-thaw", batchIssue: "cloud_preflight_before_recovery_thaw", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "incomplete-window", batchIssue: "cloud_preflight_report_mismatch", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "tampered-report", batchIssue: "cloud_preflight_archive_unverified", scopeIssue: "rollout_preflight_scope_unverified"},
		{name: "wrong-index-policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := releasePlanPreflightFixture(t, tc.name)
			server := serveReleaseFixture(t, f, nil)
			public, _ := fixtureReceiptLossWitnessKey(t)
			f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", hex.EncodeToString(public)
			raw := marshalReleasePreflightFixture(t, f.policy)
			policyFile := writeReleaseFixture(t, f.root, "release-policy.json", raw)
			digest := releaseSHA256(raw)
			if tc.name == "wrong-index-policy" {
				digest = strings.Repeat("a", 64)
			}
			index := releasePlanPreflightIndex{Version: 1, PolicySHA256: digest, CloudPreflight: f.cloudPreflight}
			indexFile := writeReleaseFixture(t, f.root, "preflight-index.json", marshalReleasePreflightFixture(t, index))
			args := []string{"check-release-plan", "lab", "compute", "--policy", policyFile, "--preflight-index", indexFile, "--artifacts", f.root}
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), args, f.policy.APIBase, releaseFixtureToken, nil, &output, server.Client().Transport)
			if tc.name == "wrong-index-policy" {
				if err == nil || output.Len() != 0 {
					t.Fatalf("index treated as approved: %v", err)
				}
				return
			}
			var report operationReleasePlanReport
			if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
				t.Fatalf("could not read plan report: %v, %v", decodeErr, err)
			}
			passed := tc.scopeIssue == ""
			if report.RolloutPreflightVerified == nil || *report.RolloutPreflightVerified != passed || report.Passed != passed ||
				(err == nil) != passed || len(report.CloudPreflight) != len(f.cloudPreflight) || report.CloudPreflight[2].Issue != tc.batchIssue ||
				strings.Contains(output.String(), "private/") || strings.Contains(output.String(), "100000000001") {
				t.Fatalf("unexpected preflight check: %+v %v", report, err)
			}
			if passed {
				if len(report.Issues) != 0 {
					t.Fatalf("verified plan had issues: %+v", report.Issues)
				}
			} else {
				wantIssues := 1
				if tc.name == "older-recovery" || tc.name == "before-thaw" {
					wantIssues = 3
				}
				if len(report.Issues) != wantIssues {
					t.Fatalf("unexpected unverified scopes: %+v", report.Issues)
				}
				for _, issue := range report.Issues {
					if issue.Code != tc.scopeIssue || issue.Case == "" {
						t.Fatalf("unverified scope not identified: %+v", issue)
					}
				}
				if tc.name == "missing-copy-source" && (report.Issues[0].CopyDirection != "source" || report.Issues[0].Kind != provider.Image) {
					t.Fatalf("copy source preflight omission not identified: %+v", report.Issues)
				}
			}
		})
	}
}

func releasePlanPreflightFixture(t *testing.T, fault string) releaseGateFixture {
	t.Helper()
	f := newReleasePlanFixture(t)
	now := f.rollout.AsOf
	f.policy.From, f.policy.RequireRolloutPreflightCoverage = now.Add(-5*time.Minute), true
	for i := range f.policy.Cases {
		f.policy.Cases[i].ExpectedResourceKind = provider.Instance
		f.rollout.Accounts[i].CredentialRevision = 7
	}
	if fault == "target-kind" {
		f.policy.Cases[2].ExpectedResourceKind = ""
		f.policy.Cases[2].Target = &releaseOperationTarget{ResourceKind: provider.Instance, AssetID: "fixture-instance"}
	}
	if fault == "missing-copy-source" {
		addReleasePlanCopyFixture(&f)
	}
	for i, c := range f.policy.Cases {
		kind, at := provider.Instance, now.Add(-time.Minute)
		if c.Action == "copy-image" {
			kind = provider.Image
		}
		if i == 2 {
			if fault == "different-kind" {
				kind = provider.Volume
			}
			if fault == "incomplete-window" {
				at = now
			}
		}
		addRolloutPreflightArchive(t, &f, c.Name, 3, releasePreflightScope{c.Provider, c.Account, c.Region, kind}, at)
	}
	switch fault {
	case "missing-kind":
		f.policy.Cases[2].ExpectedResourceKind = ""
	case "new-credential":
		f.rollout.Accounts[2].CredentialRevision++
	case "new-binding":
		f.rollout.Accounts[2].BindingFingerprint = strings.Repeat("f", 64)
	case "older-recovery", "before-thaw":
		thaw := now.Add(-2 * time.Minute)
		if fault == "before-thaw" {
			thaw = now.Add(-30 * time.Second)
		}
		f.rollout.Recovery = &dbschema.OperationRecoveryState{Generation: 1, ThawedAt: thaw}
	case "tampered-report":
		writeReleaseFixture(t, f.root, f.cloudPreflight[2].Report.Path, []byte("replaced"))
	}
	return f
}

func TestOperationReleaseRequiresApprovedResourceKind(t *testing.T) {
	for _, ledgerKind := range []provider.Kind{provider.Instance, provider.Volume} {
		t.Run(string(ledgerKind), func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.Cases[0].ExpectedResourceKind = provider.Instance
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok {
					op.ResourceKind = ledgerKind
					data = op
				}
				return http.StatusOK, data
			})
			report, err := f.run(t, server, nil, nil)
			passed := ledgerKind == provider.Instance
			if (err == nil) != passed || report.Passed != passed || len(report.Cases) != 2 {
				t.Fatalf("resource kind was not checked: %+v, %v", report.Cases, err)
			}
			if !passed && (len(report.Cases[0].Issues) != 1 || report.Cases[0].Issues[0] != "operation_resource_kind_mismatch") {
				t.Fatalf("resource kind mismatch not identified: %+v", report.Cases[0])
			}
		})
	}
}
