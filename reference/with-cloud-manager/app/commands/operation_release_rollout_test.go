package commands

import (
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

func TestReleaseRolloutCoverageUsesVerifiedCopySource(t *testing.T) {
	for _, variant := range []string{"match", "different-source", "reverse-pair", "legacy-rule", "stale-snapshot", "other-project", "duplicate-account"} {
		t.Run(variant, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireRolloutCoverage = true
			f.policy.RequireAPIRevision = true
			for i := range f.policy.Cases {
				f.policy.Cases[i].Action = "copy-image"
			}
			c := &f.policy.Cases[0]
			c.SourceAccount, c.SourceRegion = "shared-source", "ap-shanghai"
			f.rollout = &operations.ProjectRolloutSnapshot{AsOf: f.policy.Until, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Accounts: []operations.AccountRollout{
					{Account: c.Account, Provider: c.Provider, RolloutPolicy: operations.RolloutPolicy{Revision: 2,
						Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action, CopyDirection: "destination",
							PeerAccount: c.SourceAccount, PeerRegion: c.SourceRegion}}}},
					{Account: c.SourceAccount, Provider: c.Provider, Shared: true, RolloutPolicy: operations.RolloutPolicy{Revision: 3,
						Rules: []operations.RolloutRule{{Region: c.SourceRegion, Action: c.Action, CopyDirection: "source",
							PeerAccount: c.Account, PeerRegion: c.Region}}}},
				}}
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			intent := operations.ImageCopy{Account: c.SourceAccount, Region: c.SourceRegion, DestinationAccount: c.Account, DestinationRegion: c.Region}
			switch variant {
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
			}
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" {
					op.ImageCopyIntent = &operations.ImageCopyView{ImageCopy: intent, SourceRevision: 1}
					return http.StatusOK, op
				}
				return http.StatusOK, data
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
			case "legacy-rule":
				if issues := report.RolloutCoverage.Issues; len(issues) != 1 || issues[0].Code != "rollout_copy_pair_missing" {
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
