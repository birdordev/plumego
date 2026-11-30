package commands

import (
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestReleaseRolloutCoverageUsesVerifiedCopySource(t *testing.T) {
	for _, variant := range []string{"match", "changed-source-policy", "rotated-source-credential", "missing-peer", "different-source",
		"reverse-pair", "legacy-rule", "stale-snapshot", "other-project", "duplicate-account", "missing-recovery", "pre-thaw-copy"} {
		t.Run(variant, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.customDispatch = true
			f.policy.RequireRolloutCoverage = true
			f.policy.RequireAPIRevision = true
			for i := range f.policy.Cases {
				f.policy.Cases[i].Action = "copy-image"
			}
			c := &f.policy.Cases[0]
			c.SourceAccount, c.SourceRegion = "shared-source", "ap-shanghai"
			f.rollout = &operations.ProjectRolloutSnapshot{AsOf: f.policy.Until, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Recovery: &dbschema.OperationRecoveryState{},
				Accounts: []operations.AccountRollout{
					{Account: c.Account, Provider: c.Provider, CredentialRevision: 4, RolloutPolicy: operations.RolloutPolicy{Revision: 2,
						Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action, CopyDirection: "destination",
							PeerAccount: c.SourceAccount, PeerRegion: c.SourceRegion}}}},
					{Account: c.SourceAccount, Provider: c.Provider, Shared: true, CredentialRevision: 6, RolloutPolicy: operations.RolloutPolicy{Revision: 3,
						Rules: []operations.RolloutRule{{Region: c.SourceRegion, Action: c.Action, CopyDirection: "source",
							PeerAccount: c.Account, PeerRegion: c.Region}}}},
				}}
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			intent := operations.ImageCopy{Account: c.SourceAccount, Region: c.SourceRegion, DestinationAccount: c.Account, DestinationRegion: c.Region}
			binding := operations.OperationRolloutBinding{Destination: f.rollout.Accounts[0].Version(), Source: f.rollout.Accounts[1].Version()}
			switch variant {
			case "changed-source-policy":
				f.rollout.Accounts[1].Revision++
			case "rotated-source-credential":
				f.rollout.Accounts[1].CredentialRevision++
			case "missing-peer":
				f.rollout.Accounts = f.rollout.Accounts[:1]
			case "different-source":
				intent.Account = "unapproved-account"
			case "reverse-pair":
				f.rollout.Accounts[0].Rules[0].CopyDirection = "source"
				f.rollout.Accounts[1].Rules[0].CopyDirection = "destination"
			case "legacy-rule":
				f.rollout.Accounts[0].Rules[0] = operations.RolloutRule{Region: c.Region, Action: c.Action}
			case "stale-snapshot":
				f.rollout.AsOf = f.policy.Until.Add(-time.Second)
			case "other-project":
				f.rollout.Project = "wrong-project"
			case "duplicate-account":
				f.rollout.Accounts = append(f.rollout.Accounts, f.rollout.Accounts[0])
			case "missing-recovery":
				f.rollout.Recovery = nil
			case "pre-thaw-copy":
				thawedAt := f.policy.From.Add(2 * time.Minute)
				f.rollout.Recovery = &dbschema.OperationRecoveryState{Generation: 1, ThawedAt: thawedAt}
			}
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" {
					op.ImageCopyIntent = &operations.ImageCopyView{ImageCopy: intent, SourceRevision: 1}
					op.RolloutBinding = &binding
					return http.StatusOK, op
				}
				return http.StatusOK, withRolloutDispatch(data)
			})
			report, err := f.run(t, server, nil, nil)
			want := variant == "match"
			if report.RolloutCoverage == nil || report.Passed != want || report.RolloutCoverage.Passed != want || (err == nil) != want {
				t.Fatalf("copy rollout coverage: %+v %v", report, err)
			}
			switch variant {
			case "match":
				if report.RolloutCoverage.EnabledRules != 2 || report.RolloutCoverage.AccountRevisions[c.SourceAccount] != "3" {
					t.Fatalf("rollout configuration not captured: %+v", report.RolloutCoverage)
				}
			case "changed-source-policy", "rotated-source-credential":
				if issues := report.RolloutCoverage.Issues; len(issues) != 2 || issues[0].Code != "rollout_copy_revision_unverified" ||
					issues[1].Code != "rollout_copy_revision_unverified" {
					t.Fatalf("copy evidence did not bind the source revision: %+v", report)
				}
			case "different-source":
				if len(report.Cases[0].Issues) != 1 || report.Cases[0].Issues[0] != "rollout_source_unverified" ||
					len(report.RolloutCoverage.Issues) != 2 {
					t.Fatalf("unverified copy provided coverage: %+v", report)
				}
			case "reverse-pair":
				if issues := report.RolloutCoverage.Issues; len(issues) != 2 || issues[0].Code != "rollout_copy_pair_unverified" ||
					issues[1].Code != "rollout_copy_pair_unverified" || !report.Cases[0].Passed {
					t.Fatalf("unverified reverse path passed: %+v", report)
				}
			case "pre-thaw-copy":
				if issues := report.RolloutCoverage.Issues; len(issues) != 2 || issues[0].Code != "rollout_copy_pair_unverified" ||
					issues[1].Code != "rollout_copy_pair_unverified" || !report.Cases[0].Passed {
					t.Fatalf("pre-thaw copy covered current rollout scopes: %+v", report)
				}
			case "missing-peer":
				if issues := report.RolloutCoverage.Issues; len(issues) != 1 || issues[0].Code != "rollout_copy_pair_unverified" {
					t.Fatalf("copy evidence covered an unavailable peer: %+v", report)
				}
			case "legacy-rule":
				if issues := report.RolloutCoverage.Issues; len(issues) != 2 || issues[0].Code != "rollout_copy_pair_missing" ||
					issues[1].Code != "rollout_copy_pair_unverified" {
					t.Fatalf("unqualified copy rule passed: %+v", report)
				}
			default:
				if len(report.RolloutCoverage.Issues) != 1 || report.RolloutCoverage.Issues[0].Code != "rollout_snapshot_unverified" {
					t.Fatalf("bad rollout snapshot received evidence: %+v", report.RolloutCoverage)
				}
			}
		})
	}
}

func TestReleaseRolloutRequiresCurrentPolicyAndCredentials(t *testing.T) {
	for _, vendor := range []string{provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS} {
		t.Run(vendor, func(t *testing.T) {
			for _, scenario := range []struct {
				name, rolloutIssue, caseIssue    string
				currentPolicy, currentCredential int64
				hasBinding, hasDispatch          bool
			}{
				{name: "match", currentPolicy: 2, currentCredential: 7, hasBinding: true, hasDispatch: true},
				{name: "legacy", currentPolicy: 2, currentCredential: 7, hasDispatch: true, rolloutIssue: "rollout_revision_unverified"},
				{name: "rule-republished", currentPolicy: 3, currentCredential: 7, hasBinding: true, hasDispatch: true, rolloutIssue: "rollout_revision_unverified"},
				{name: "credential-rotated", currentPolicy: 2, currentCredential: 8, hasBinding: true, hasDispatch: true, rolloutIssue: "rollout_revision_unverified"},
				{name: "no-dispatch", currentPolicy: 2, currentCredential: 7, hasBinding: true, rolloutIssue: "rollout_scope_unverified", caseIssue: "rollout_dispatch_unverified"},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					f := newReleaseGateFixture(t)
					f.customDispatch = true
					f.policy.RequireAPIRevision, f.policy.RequireRolloutCoverage = true, true
					for i := range f.policy.Cases {
						f.policy.Cases[i].Provider = vendor
					}
					c := f.policy.Cases[0]
					f.rollout = &operations.ProjectRolloutSnapshot{AsOf: f.policy.Until, Tenant: f.policy.Tenant, Project: f.policy.Project,
						Recovery: &dbschema.OperationRecoveryState{},
						Accounts: []operations.AccountRollout{{Account: c.Account, Provider: vendor, CredentialRevision: scenario.currentCredential,
							RolloutPolicy: operations.RolloutPolicy{Revision: scenario.currentPolicy,
								Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action}}}}}}
					f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
					server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
						if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" && scenario.hasBinding {
							op.RolloutBinding = &operations.OperationRolloutBinding{Destination: operations.RolloutVersion{PolicyRevision: 2, CredentialRevision: 7}}
							data = op
						}
						if scenario.hasDispatch {
							data = withRolloutDispatch(data)
						}
						return http.StatusOK, data
					})
					report, err := f.run(t, server, nil, nil)
					want := scenario.rolloutIssue == ""
					if report.RolloutCoverage == nil || report.Passed != want || (err == nil) != want {
						t.Fatalf("unexpected rollout result: %+v %v", report, err)
					}
					if issues := report.RolloutCoverage.Issues; !want && (len(issues) != 1 || issues[0].Code != scenario.rolloutIssue) {
						t.Fatalf("missing %s: %+v", scenario.rolloutIssue, report.RolloutCoverage)
					}
					if issues := report.Cases[0].Issues; scenario.caseIssue != "" && (len(issues) != 1 || issues[0] != scenario.caseIssue) {
						t.Fatalf("missing %s: %+v", scenario.caseIssue, report.Cases[0])
					}
				})
			}
		})
	}
}

func withRolloutDispatch(data any) any {
	if page, ok := data.(operations.EventPage); ok && !page.HasMore && page.Events[0].Status == "succeeded" {
		dispatch := operations.OperationEvent{Sequence: page.Events[0].Sequence - 1, Status: "applying", RecordedAt: page.Events[0].RecordedAt}
		page.Events = append([]operations.OperationEvent{dispatch}, page.Events...)
		return page
	}
	return data
}
