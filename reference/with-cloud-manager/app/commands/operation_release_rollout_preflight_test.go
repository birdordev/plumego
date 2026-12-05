package commands

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestReleaseRolloutPreflightMatchesActiveScopes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, issue string
		kind        provider.Kind
	}{
		{name: "matching-bound-evidence"},
		{name: "different-region", issue: "rollout_preflight_scope_unverified", kind: provider.Instance},
		{name: "different-kind", issue: "rollout_preflight_scope_unverified", kind: provider.Instance},
		{name: "different-account", issue: "rollout_preflight_scope_unverified", kind: provider.Instance},
		{name: "unbound-report", issue: "rollout_preflight_scope_unverified", kind: provider.Instance},
		{name: "unknown-ledger-kind", issue: "rollout_preflight_kind_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := rolloutPreflightFixture(t)
			c := f.policy.Cases[0]
			entry := releasePreflightScope{c.Provider, c.Account, c.Region, provider.Instance}
			ledgerKind, version := provider.Instance, 3
			switch tc.name {
			case "different-region":
				entry.region = "ap-shanghai"
			case "different-kind":
				entry.kind = provider.Volume
			case "different-account":
				entry.account = "another-account"
				f.rollout.Accounts = append(f.rollout.Accounts, operations.AccountRollout{Account: entry.account, Provider: c.Provider,
					CredentialRevision: 7, RolloutPolicy: operations.RolloutPolicy{Revision: 1, Rules: []operations.RolloutRule{}}})
			case "unbound-report":
				version = 2
			case "unknown-ledger-kind":
				ledgerKind = ""
			}
			addRolloutPreflightArchive(t, &f, "inventory", version, entry, f.policy.From)
			binding := operations.OperationRolloutBinding{Destination: f.rollout.Accounts[0].Version()}
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" {
					op.ResourceKind, op.RolloutBinding = ledgerKind, &binding
					data = op
				}
				return http.StatusOK, withRolloutDispatch(data)
			})
			report, err := f.run(t, server, nil, nil)
			assertRolloutPreflightReport(t, report, err, tc.issue, c, tc.kind, "")
		})
	}
}

func TestReleaseRolloutPreflightRequiresBothCopyEndpoints(t *testing.T) {
	t.Parallel()
	for _, missing := range []string{"", "source", "destination"} {
		name := missing
		if name == "" {
			name = "both-endpoints"
		}
		t.Run(name, func(t *testing.T) {
			f := rolloutPreflightFixture(t)
			for i := range f.policy.Cases {
				f.policy.Cases[i].Action = "copy-image"
			}
			c := &f.policy.Cases[0]
			c.SourceAccount, c.SourceRegion = "source", "ap-shanghai"
			f.rollout.Accounts[0].Rules = []operations.RolloutRule{{Region: c.Region, Action: c.Action, CopyDirection: "destination",
				PeerAccount: c.SourceAccount, PeerRegion: c.SourceRegion}}
			f.rollout.Accounts = append(f.rollout.Accounts, operations.AccountRollout{Account: c.SourceAccount, Provider: c.Provider, Shared: true,
				CredentialRevision: 7, RolloutPolicy: operations.RolloutPolicy{Revision: 4, Rules: []operations.RolloutRule{{
					Region: c.SourceRegion, Action: c.Action, CopyDirection: "source", PeerAccount: c.Account, PeerRegion: c.Region,
				}}}})
			if missing != "source" {
				addRolloutPreflightArchive(t, &f, "source", 3, releasePreflightScope{c.Provider, c.SourceAccount, c.SourceRegion, provider.Image}, f.policy.From)
			}
			if missing != "destination" {
				addRolloutPreflightArchive(t, &f, "destination", 3, releasePreflightScope{c.Provider, c.Account, c.Region, provider.Image}, f.policy.From)
			}
			var reads atomic.Int32
			binding := operations.OperationRolloutBinding{Destination: f.rollout.Accounts[0].Version(), Source: f.rollout.Accounts[1].Version()}
			server := serveReleaseFixture(t, f, func(r *http.Request, data any) (int, any) {
				if strings.HasSuffix(r.URL.Path, "/operation-rollout") {
					reads.Add(1)
				}
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" {
					op.ResourceKind, op.RolloutBinding = provider.Image, &binding
					op.ImageCopyIntent = &operations.ImageCopyView{ImageCopy: operations.ImageCopy{Account: c.SourceAccount, Region: c.SourceRegion,
						DestinationAccount: c.Account, DestinationRegion: c.Region}, SourceRevision: 1}
					data = op
				}
				return http.StatusOK, withRolloutDispatch(data)
			})
			report, err := f.run(t, server, nil, nil)
			expected := *c
			issue := ""
			if missing != "" {
				issue = "rollout_preflight_scope_unverified"
			}
			if missing == "source" {
				expected.Account, expected.Region = c.SourceAccount, c.SourceRegion
			}
			assertRolloutPreflightReport(t, report, err, issue, expected, provider.Image, missing)
			wantReads := int32(1)
			if issue == "" {
				wantReads++
			}
			if reads.Load() != wantReads {
				t.Fatalf("expected %d rollout snapshot reads, got %d", wantReads, reads.Load())
			}
		})
	}
}

func TestReleaseRolloutPreflightRequiresPostThawReport(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		fromThaw time.Duration
		issue    string
	}{
		{"before thaw", -time.Second, "cloud_preflight_before_recovery_thaw"},
		{"at thaw", 0, "cloud_preflight_before_recovery_thaw"},
		{"after thaw", time.Second, ""},
		{"missing account proof", time.Second, "cloud_preflight_account_bindings_unverified"},
		{"missing recovery", time.Second, "cloud_preflight_recovery_binding_unverified"},
		{"old generation", time.Second, "cloud_preflight_recovery_binding_unverified"},
		{"same generation on a different restore", time.Second, "cloud_preflight_recovery_binding_unverified"},
		{"during freeze", time.Second, "cloud_preflight_recovery_binding_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := rolloutPreflightFixture(t)
			thawedAt := f.policy.From.Add(time.Minute)
			current := dbschema.OperationRecoveryState{Generation: 1, ThawedAt: thawedAt}
			archived := current
			f.rollout.Recovery = &archived
			switch tc.name {
			case "missing recovery":
				f.rollout.Recovery = nil
			case "old generation":
				archived = dbschema.OperationRecoveryState{}
			case "same generation on a different restore":
				archived.ThawedAt = thawedAt.Add(-time.Second)
			case "during freeze":
				archived = dbschema.OperationRecoveryState{Generation: 1, Frozen: true}
			}
			c := f.policy.Cases[0]
			addRolloutPreflightArchive(t, &f, "inventory", 3, releasePreflightScope{c.Provider, c.Account, c.Region, provider.Instance}, thawedAt.Add(tc.fromThaw))
			if tc.name == "missing account proof" {
				f.rollout.Accounts[0].BindingFingerprint = ""
			}
			f.rollout.Recovery = &current
			binding := operations.OperationRolloutBinding{Destination: f.rollout.Accounts[0].Version()}
			server := serveReleaseFixture(t, f, func(_ *http.Request, data any) (int, any) {
				if op, ok := data.(operations.Operation); ok && op.Status == "succeeded" {
					op.ResourceKind, op.RolloutBinding = provider.Instance, &binding
					data = op
				}
				return http.StatusOK, withRolloutDispatch(data)
			})
			report, err := f.run(t, server, nil, nil)
			want := tc.issue == ""
			if (err == nil) != want || report.Passed != want || len(report.CloudPreflight) != 1 {
				t.Fatalf("unexpected post-thaw report: %+v, error = %v", report, err)
			}
			batch := report.CloudPreflight[0]
			if batch.Passed != want || batch.Issue != tc.issue ||
				batch.BindingsVerified == nil || *batch.BindingsVerified != (tc.issue != "cloud_preflight_account_bindings_unverified") {
				t.Fatalf("unexpected preflight verification: %+v", batch)
			}
		})
	}
}

func rolloutPreflightFixture(t *testing.T) releaseGateFixture {
	t.Helper()
	f := newReleaseGateFixture(t)
	f.customDispatch = true
	f.policy.RequireAPIRevision, f.policy.RequireRolloutCoverage, f.policy.RequireRolloutPreflightCoverage = true, true, true
	c := f.policy.Cases[0]
	f.rollout = &operations.ProjectRolloutSnapshot{AsOf: f.policy.Until, Tenant: f.policy.Tenant, Project: f.policy.Project,
		Recovery: &dbschema.OperationRecoveryState{},
		Accounts: []operations.AccountRollout{{Account: c.Account, Provider: c.Provider, CredentialRevision: 7,
			RolloutPolicy: operations.RolloutPolicy{Revision: 2, Rules: []operations.RolloutRule{{Region: c.Region, Action: c.Action}}}}}}
	f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
	return f
}

func addRolloutPreflightArchive(t *testing.T, f *releaseGateFixture, name string, version int, scope releasePreflightScope, at time.Time) {
	t.Helper()
	minimum := 1
	entry := cloudPreflightCase{Name: name, Provider: scope.provider, CredentialRef: "private/" + scope.account, ExpectedIdentity: "100000000001",
		Region: scope.region, Kind: scope.kind, MinimumObjects: &minimum, MaxRequests: 2}
	manifest := cloudPreflightManifest{Version: version, Cases: []cloudPreflightCase{entry}}
	report := cloudPreflightReport{Version: 1, BuildRevision: f.policy.Revision, StartedAt: at, FinishedAt: at.Add(time.Second), Passed: true,
		Cases: []cloudPreflightResult{{Name: name, Provider: scope.provider, Region: scope.region, Kind: scope.kind, Requests: 2, MaxRequests: 2,
			Pages: 1, Objects: 1, MinimumObjects: minimum, Completed: true, Passed: true}}}
	if version == 3 {
		manifest.Tenant, manifest.Project, manifest.Cases[0].Account = f.policy.Tenant, f.policy.Project, scope.account
		report.Cases[0].ProfileRevision = 7
		report.Binding = &cloudPreflightProjectBinding{Tenant: manifest.Tenant, Project: manifest.Project,
			Revisions: map[string]int64{scope.account: 7}, Recovery: f.rollout.Recovery}
		binding := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}
		for i := range f.rollout.Accounts {
			if f.rollout.Accounts[i].Account == scope.account {
				f.rollout.Accounts[i].BindingFingerprint = binding.Fingerprint()
			}
		}
	}
	input := marshalReleasePreflightFixture(t, manifest)
	report.ManifestSHA256 = releaseSHA256(input)
	output := marshalReleasePreflightFixture(t, report)
	manifestPath, reportPath := name+"-preflight.json", name+"-result.json"
	writeReleaseFixture(t, f.root, manifestPath, input)
	writeReleaseFixture(t, f.root, reportPath, output)
	f.policy.CloudPreflight = append(f.policy.CloudPreflight, releaseCloudPreflightPolicy{Name: name, ManifestSHA256: report.ManifestSHA256})
	f.cloudPreflight = append(f.cloudPreflight, releaseCloudPreflightArchive{Name: name,
		Manifest: releaseArtifact{Path: manifestPath, SHA256: report.ManifestSHA256}, Report: releaseArtifact{Path: reportPath, SHA256: releaseSHA256(output)}})
}

func assertRolloutPreflightReport(t *testing.T, report operationReleaseReport, err error, issue string, scope operationReleaseCase, kind provider.Kind, direction string) {
	t.Helper()
	passed := issue == ""
	if (err == nil) != passed || report.Passed != passed || report.RolloutCoverage == nil || report.RolloutCoverage.Passed != passed {
		t.Fatalf("pass = %t, coverage = %+v, preflight = %+v, error = %v", report.Passed, report.RolloutCoverage, report.CloudPreflight, err)
	}
	for _, batch := range report.CloudPreflight {
		if !batch.Passed {
			t.Fatalf("expected approved archive to pass independently: %+v", batch)
		}
	}
	issues := report.RolloutCoverage.Issues
	if !passed && (len(issues) != 1 || issues[0].Code != issue || issues[0].Account != scope.Account || issues[0].Region != scope.Region ||
		issues[0].Kind != kind || issues[0].CopyDirection != direction) {
		t.Fatalf("missing issue %s for account %s / region %s: %+v", issue, scope.Account, scope.Region, issues)
	}
}
