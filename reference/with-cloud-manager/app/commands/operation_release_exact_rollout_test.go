package commands

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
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

func TestReleaseExactRolloutCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		reads       int32
	}{
		{name: "stable", reads: 2},
		{name: "account-frozen", issue: "rollout_rule_not_enabled", reads: 1},
		{name: "extra-rule", issue: "rollout_scope_unverified", reads: 1},
		{name: "stale-initial-time", issue: "rollout_snapshot_unverified", reads: 1},
		{name: "future-initial-time", issue: "rollout_snapshot_unverified", reads: 1},
		{name: "rule-disabled-during-verification", issue: "rollout_snapshot_changed", reads: 2},
		{name: "credential-rotated-during-verification", issue: "rollout_snapshot_changed", reads: 2},
		{name: "same-timestamp-replayed", issue: "rollout_snapshot_not_advanced", reads: 2},
		{name: "final-api-unavailable", issue: "rollout_snapshot_unverified", reads: 2},
		{name: "worker-revision-required", reads: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision, f.policy.RequireWorkerRevision = true, true
			f.policy.RequireRolloutCoverage, f.policy.RequireExactRolloutCoverage = true, true
			if tc.name == "worker-revision-required" {
				f.policy.RequireWorkerRevision = false
			}
			c := f.policy.Cases[0]
			asOf := time.Now().UTC().Add(-time.Second)
			account := operations.AccountRollout{Account: c.Account, Provider: c.Provider, CredentialRevision: 4,
				RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action}}}}
			binding := account.Version()
			f.rollout = &operations.ProjectRolloutSnapshot{Tenant: f.policy.Tenant, Project: f.policy.Project, AsOf: asOf,
				Accounts: []operations.AccountRollout{account}, Recovery: &dbschema.OperationRecoveryState{}}
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			var reads atomic.Int32
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				switch value := data.(type) {
				case operations.Operation:
					if value.Status == "succeeded" {
						value.RolloutBinding = &operations.OperationRolloutBinding{Destination: binding}
					}
					return http.StatusOK, value
				case operations.ProjectRolloutSnapshot:
					read := reads.Add(1)
					value.Accounts = slices.Clone(value.Accounts)
					if read == 1 {
						switch tc.name {
						case "account-frozen":
							value.Accounts[0].Rules = []operations.RolloutRule{}
						case "extra-rule":
							value.Accounts[0].Rules = append(slices.Clone(account.Rules), operations.RolloutRule{Region: c.Region, Action: "stop"})
						case "stale-initial-time":
							value.AsOf = asOf.Add(-time.Minute)
						case "future-initial-time":
							value.AsOf = asOf.Add(time.Minute)
						}
						return http.StatusOK, value
					}
					value.AsOf = asOf.Add(time.Second)
					switch tc.name {
					case "rule-disabled-during-verification":
						value.Accounts[0].Rules = []operations.RolloutRule{}
					case "credential-rotated-during-verification":
						value.Accounts[0].CredentialRevision++
					case "same-timestamp-replayed":
						value.AsOf = asOf
					case "final-api-unavailable":
						return http.StatusServiceUnavailable, nil
					}
					return http.StatusOK, value
				default:
					return http.StatusOK, data
				}
			})
			report, err := f.run(t, server, nil, nil)
			if reads.Load() != tc.reads {
				t.Fatalf("放量快照读取 %d 次，预期 %d 次", reads.Load(), tc.reads)
			}
			if tc.reads == 0 {
				if err == nil || report.RolloutCoverage != nil {
					t.Fatal("缺少 Worker 构建约束的精确放量策略应被拒绝")
				}
				return
			}
			coverage := report.RolloutCoverage
			want := tc.issue == ""
			if coverage == nil || !coverage.ExactRulesRequired || (err == nil) != want || report.Passed != want || coverage.Passed != want {
				t.Fatalf("精确放量结果不符预期，报告=%+v，错误=%v", report, err)
			}
			if want && (coverage.AsOf == nil || !coverage.AsOf.Equal(asOf.Add(time.Second))) {
				t.Fatal("报告未使用最终放量快照时间")
			}
			if !want && (len(coverage.Issues) != 1 || coverage.Issues[0].Code != tc.issue) {
				t.Fatalf("期望问题 %q，得到 %+v", tc.issue, coverage.Issues)
			}
			if tc.name == "account-frozen" {
				reads.Store(0)
				assertExactRolloutDraftRejected(t, f, server)
			}
		})
	}
}

func assertExactRolloutDraftRejected(t *testing.T, f releaseGateFixture, server *httptest.Server) {
	t.Helper()
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.policy.APIBase, f.policy.ReviewerPublicKey = server.URL+"/prefix", hex.EncodeToString(public)
	policy := writeReleaseFixture(t, t.TempDir(), "policy.json", marshalReleasePreflightFixture(t, f.policy))
	var output bytes.Buffer
	if err := runReleaseSelection(t, server, f.root, policy, releaseLifecycleSelection(f.records), &output); err == nil ||
		!strings.Contains(err.Error(), "rollout_rule_not_enabled") || output.Len() != 0 {
		t.Fatalf("规则停用时生成了待签草稿，错误=%v", err)
	}
}

func TestExactRolloutReportsMissingDirectionalPeer(t *testing.T) {
	const vendor = provider.HuaweiECS
	c := operationReleaseCase{Name: "copy", Provider: vendor, Account: "target", Region: "cn-north-4", Action: "copy-image",
		ExpectedStatus: "succeeded", SourceAccount: "source", SourceRegion: "cn-south-1"}
	destination := operations.AccountRollout{Account: c.Account, Provider: vendor, CredentialRevision: 2,
		RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action,
			CopyDirection: "destination", PeerAccount: c.SourceAccount, PeerRegion: c.SourceRegion}}}}
	source := operations.AccountRollout{Account: c.SourceAccount, Provider: vendor, CredentialRevision: 3,
		RolloutPolicy: operations.RolloutPolicy{Revision: 3, Rules: []operations.RolloutRule{}}}
	ledger := map[string]releaseVerifiedOperation{c.Name: {binding: &operations.OperationRolloutBinding{
		Destination: destination.Version(), Source: source.Version()}}}
	snapshot := &operations.ProjectRolloutSnapshot{Accounts: []operations.AccountRollout{source, destination}, Recovery: &dbschema.OperationRecoveryState{}}
	result := verifyReleaseRollout(snapshot, []operationReleaseCase{c}, ledger, nil, true)
	if result.Passed || len(result.Issues) != 2 || result.Issues[0].Code != "rollout_copy_pair_unverified" ||
		result.Issues[1] != (releaseRolloutIssue{Code: "rollout_rule_not_enabled", Case: c.Name, Provider: vendor, Account: c.SourceAccount,
			Region: c.SourceRegion, Action: c.Action, CopyDirection: "source", PeerAccount: c.Account, PeerRegion: c.Region}) {
		t.Fatalf("报告未标出缺少的源方向规则 %+v", result.Issues)
	}
}
