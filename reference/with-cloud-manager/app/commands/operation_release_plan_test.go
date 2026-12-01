package commands

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestCheckOperationReleasePlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		issues []string
	}{
		{name: "three-clouds"},
		{name: "copy-pair"},
		{name: "copy-half", issues: []string{"rollout_rule_not_enabled"}},
		{name: "missing-account", issues: []string{"rollout_rule_not_enabled"}},
		{name: "missing-allowlist", issues: []string{"rollout_allowlist_missing", "rollout_rule_not_enabled"}},
		{name: "additional-rule", issues: []string{"rollout_rule_unplanned"}},
		{name: "wrong-revision", issues: []string{"api_revision_unverified"}},
		{name: "standby", issues: []string{"rollout_snapshot_unverified"}},
		{name: "wrong-scope", issues: []string{"rollout_snapshot_unverified"}},
		{name: "frozen", issues: []string{"rollout_recovery_frozen"}},
		{name: "stale-snapshot", issues: []string{"rollout_snapshot_outside_read_window"}},
		{name: "future-snapshot", issues: []string{"rollout_snapshot_outside_read_window"}},
		{name: "closed-window", issues: []string{"release_plan_window_closed"}},
		{name: "no-priority-cases", issues: []string{"release_plan_priority_scope_missing"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleasePlanFixture(t)
			switch tc.name {
			case "copy-pair", "copy-half":
				addReleasePlanCopyFixture(&f)
				if tc.name == "copy-half" {
					f.rollout.Accounts = f.rollout.Accounts[:3]
				}
			case "missing-account":
				f.rollout.Accounts = f.rollout.Accounts[:2]
			case "missing-allowlist":
				f.rollout.Accounts[2].Revision, f.rollout.Accounts[2].Rules = 0, []operations.RolloutRule{}
			case "additional-rule":
				f.rollout.Accounts[0].Rules = append(f.rollout.Accounts[0].Rules, operations.RolloutRule{Region: "ap-guangzhou", Action: "stop"})
			case "wrong-revision":
				f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, strings.Repeat("f", 40)) }
			case "wrong-scope":
				f.rollout.Project = "other-project"
			case "frozen":
				f.rollout.Recovery = &dbschema.OperationRecoveryState{Frozen: true, Generation: 1}
			case "stale-snapshot":
				f.rollout.AsOf = f.rollout.AsOf.Add(-time.Minute)
			case "future-snapshot":
				f.rollout.AsOf = f.rollout.AsOf.Add(time.Minute)
			case "closed-window":
				f.policy.From, f.policy.Until = f.policy.From.Add(-3*time.Hour), f.policy.Until.Add(-3*time.Hour)
			case "no-priority-cases":
				f.policy.Cases = []operationReleaseCase{{Name: "aws-start", Provider: "aws-ec2", Account: "aws", Region: "us-east-1",
					Action: "start", ExpectedStatus: "succeeded"}}
			}
			var requests atomic.Int32
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				requests.Add(1)
				if r.URL.Path != "/prefix/v1/tenants/lab/projects/compute/operation-rollout" || r.URL.RawQuery != "" {
					t.Errorf("unexpected plan API request: %s", r.URL)
				}
				if tc.name == "standby" {
					return http.StatusServiceUnavailable, nil
				}
				return http.StatusOK, data
			})
			public, _ := fixtureReceiptLossWitnessKey(t)
			f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", hex.EncodeToString(public)
			raw := marshalReleasePreflightFixture(t, f.policy)
			file := writeReleaseFixture(t, f.root, "release-plan.json", raw)
			var output bytes.Buffer
			err := RunOperationsClient(t.Context(), []string{"check-release-plan", "lab", "compute", "--policy", file},
				f.policy.APIBase, releaseFixtureToken, nil, &output, server.Client().Transport)
			var report operationReleasePlanReport
			if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
				t.Fatalf("could not decode plan check: %v, command error %v", decodeErr, err)
			}
			var codes []string
			for _, issue := range report.Issues {
				codes = append(codes, issue.Code)
			}
			pass := len(tc.issues) == 0
			if (err == nil) != pass || report.Passed != pass || !slices.Equal(codes, tc.issues) ||
				report.PolicySHA256 != releaseSHA256(raw) || strings.Contains(output.String(), releaseFixtureToken) {
				t.Fatalf("unexpected plan check: %+v %v", report, err)
			}
			wantRequests := int32(1)
			if tc.name == "closed-window" || tc.name == "no-priority-cases" {
				wantRequests = 0
			}
			if requests.Load() != wantRequests {
				t.Fatalf("plan sent %d requests, want %d", requests.Load(), wantRequests)
			}
			switch tc.name {
			case "three-clouds":
				if !report.APIRevisionVerified || report.PlannedRules != 3 || report.EnabledRules != 3 || report.AsOf == nil ||
					report.AccountRevisions["huawei"] != "2" || report.CredentialRevisions["alibaba"] != "3" {
					t.Fatalf("three-cloud scope not recorded: %+v", report)
				}
			case "copy-half":
				issue := report.Issues[0]
				if issue.Case != "copy" || issue.Account != "tencent-source" || issue.CopyDirection != "source" || issue.PeerAccount != "tencent" {
					t.Fatalf("missing copy peer was not identified: %+v", issue)
				}
			}
		})
	}
}

func newReleasePlanFixture(t *testing.T) releaseGateFixture {
	t.Helper()
	f := newReleaseGateFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f.policy.From, f.policy.Until = now.Add(time.Minute), now.Add(time.Hour)
	f.policy.RequireAPIRevision, f.policy.RequireRolloutCoverage = true, true
	f.policy.Cases = []operationReleaseCase{
		{Name: "tencent-start", Provider: provider.TencentCVM, Account: "tencent", Region: "ap-guangzhou", Action: "start", ExpectedStatus: "succeeded"},
		{Name: "alibaba-stop", Provider: provider.AlibabaECS, Account: "alibaba", Region: "cn-hangzhou", Action: "stop", ExpectedStatus: "succeeded"},
		{Name: "huawei-start", Provider: provider.HuaweiECS, Account: "huawei", Region: "cn-north-4", Action: "start", ExpectedStatus: "succeeded"},
	}
	f.rollout = &operations.ProjectRolloutSnapshot{AsOf: now, Tenant: f.policy.Tenant, Project: f.policy.Project, Recovery: &dbschema.OperationRecoveryState{}}
	for _, c := range f.policy.Cases {
		f.rollout.Accounts = append(f.rollout.Accounts, operations.AccountRollout{Account: c.Account, Provider: c.Provider, CredentialRevision: 3,
			RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action}}}})
	}
	f.headers = func(_ *http.Request, h http.Header) { h.Set(models.BuildRevisionHeader, f.policy.Revision) }
	return f
}

func addReleasePlanCopyFixture(f *releaseGateFixture) {
	const source, destination = "tencent-source", "tencent"
	f.policy.Cases = append(f.policy.Cases, operationReleaseCase{Name: "copy", Provider: provider.TencentCVM, Account: destination, Region: "ap-guangzhou",
		Action: "copy-image", ExpectedStatus: "succeeded", SourceAccount: source, SourceRegion: "ap-shanghai"})
	f.rollout.Accounts[0].Rules = append(f.rollout.Accounts[0].Rules,
		operations.RolloutRule{Region: "ap-guangzhou", Action: "copy-image", CopyDirection: "destination", PeerAccount: source, PeerRegion: "ap-shanghai"})
	f.rollout.Accounts = append(f.rollout.Accounts, operations.AccountRollout{Account: source, Provider: provider.TencentCVM, Shared: true, CredentialRevision: 3,
		RolloutPolicy: operations.RolloutPolicy{Revision: 1, Rules: []operations.RolloutRule{
			{Region: "ap-shanghai", Action: "copy-image", CopyDirection: "source", PeerAccount: destination, PeerRegion: "ap-guangzhou"},
		}}})
}
