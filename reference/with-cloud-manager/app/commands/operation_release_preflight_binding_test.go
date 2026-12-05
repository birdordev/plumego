package commands

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestOperationReleaseChecksLiveCloudPreflightBindings(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name, issue string
		lastStatus  int
		changed     bool
	}{
		{name: "current"},
		{name: "old-report-without-profile-revision", issue: "cloud_preflight_profile_revisions_unverified"},
		{name: "different-profile-revision", issue: "cloud_preflight_profile_revisions_unverified"},
		{name: "new-credential", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "same-revision-other-identity", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "same-revision-other-reference", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "partial-snapshot-fingerprints", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "legacy-snapshot-without-fingerprints"},
		{name: "account-no-longer-writable", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "stale-read-replica", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "wrong-report-project", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "wrong-manifest-project", issue: "cloud_preflight_manifest_scope_mismatch"},
		{name: "old-report-without-binding", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "reordered final accounts"},
		{name: "credential changed during verification", changed: true},
		{name: "recovery frozen during verification", changed: true},
		{name: "binding fingerprint changed during verification", changed: true},
		{name: "action enabled during verification", changed: true},
		{name: "final snapshot unavailable", lastStatus: http.StatusServiceUnavailable},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newCloudPreflightReleaseGateFixture(t, nil)
			rollout := operations.ProjectRolloutSnapshot{Tenant: f.policy.Tenant, Project: f.policy.Project, AsOf: f.policy.Until,
				Recovery: &dbschema.OperationRecoveryState{}}
			for i := range f.cloudPreflight {
				accounts := bindPreflightReleaseFixture(t, &f, i, scenario.name)
				rollout.Accounts = append(rollout.Accounts, accounts...)
			}
			switch scenario.name {
			case "new-credential":
				rollout.Accounts[0].CredentialRevision++
			case "account-no-longer-writable":
				rollout.Accounts = rollout.Accounts[1:]
			case "stale-read-replica":
				rollout.AsOf = rollout.AsOf.Add(-time.Minute)
			}
			f.rollout = &rollout
			var calls atomic.Int32
			server := serveReleaseFixture(t, f, func(r *http.Request, value any) (int, any) {
				if strings.HasSuffix(r.URL.Path, "/operation-rollout") {
					if calls.Add(1) == 2 {
						if scenario.lastStatus != 0 {
							return scenario.lastStatus, nil
						}
						latest := rollout
						latest.AsOf = latest.AsOf.Add(time.Second)
						latest.Accounts = slices.Clone(rollout.Accounts)
						switch scenario.name {
						case "reordered final accounts":
							slices.Reverse(latest.Accounts)
						case "credential changed during verification":
							latest.Accounts[0].CredentialRevision++
						case "recovery frozen during verification":
							latest.Recovery = &dbschema.OperationRecoveryState{Generation: 1, Frozen: true}
						case "binding fingerprint changed during verification":
							latest.Accounts[0].BindingFingerprint = strings.Repeat("f", 64)
						case "action enabled during verification":
							latest.Accounts[0].Revision++
							latest.Accounts[0].Rules = []operations.RolloutRule{{Region: "region", Action: "start"}}
						}
						return http.StatusOK, latest
					}
				}
				return http.StatusOK, value
			})
			report, err := f.run(t, server, nil, nil)
			preflightPassed := scenario.issue == ""
			passed := preflightPassed && !scenario.changed && scenario.lastStatus == 0
			wantCalls := int32(1)
			if preflightPassed {
				wantCalls++
			}
			if (err == nil) != passed || report.Passed != passed || len(report.CloudPreflight) != 2 || calls.Load() != wantCalls {
				t.Fatalf("report passed = %t, preflight = %+v, reads = %d, error = %v", report.Passed, report.CloudPreflight, calls.Load(), err)
			}
			var issue string
			if scenario.changed {
				issue = "rollout_snapshot_changed"
			}
			if scenario.lastStatus != 0 {
				issue = "rollout_snapshot_unverified"
			}
			if report.RolloutSnapshotIssue != issue {
				t.Fatalf("final snapshot issue = %q, want %q", report.RolloutSnapshotIssue, issue)
			}
			got := report.CloudPreflight[0]
			if got.Passed != preflightPassed || got.Issue != scenario.issue || (preflightPassed && (got.BindingsVerified == nil || !*got.BindingsVerified)) {
				t.Fatalf("project binding mismatch: %+v", got)
			}
		})
	}
}

func bindPreflightReleaseFixture(t *testing.T, f *releaseGateFixture, index int, scenario string) []operations.AccountRollout {
	t.Helper()
	file := &f.cloudPreflight[index]
	var manifest cloudPreflightManifest
	var report cloudPreflightReport
	for _, input := range []struct {
		name  string
		value any
	}{{file.Manifest.Path, &manifest}, {file.Report.Path, &report}} {
		data, err := os.ReadFile(filepath.Join(f.root, input.name))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, input.value); err != nil {
			t.Fatal(err)
		}
	}
	manifest.Version, manifest.Tenant, manifest.Project = 3, f.policy.Tenant, f.policy.Project
	report.Binding = &cloudPreflightProjectBinding{Tenant: manifest.Tenant, Project: manifest.Project, Revisions: map[string]int64{}}
	accounts := make([]operations.AccountRollout, 0, len(manifest.Cases))
	for i := range manifest.Cases {
		entry := &manifest.Cases[i]
		entry.Account = entry.Name + "-account"
		report.Binding.Revisions[entry.Account] = 8
		report.Cases[i].ProfileRevision = 8
		current := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}
		if index == 0 && i == 0 {
			switch scenario {
			case "same-revision-other-identity":
				current.RemoteIdentity = "different-remote-identity"
			case "same-revision-other-reference":
				current.CredentialRef = "different/reader/profile"
			}
		}
		fingerprint := current.Fingerprint()
		if scenario == "legacy-snapshot-without-fingerprints" || (scenario == "partial-snapshot-fingerprints" && index == 0 && i == 0) {
			fingerprint = ""
		}
		accounts = append(accounts, operations.AccountRollout{Account: entry.Account, Provider: entry.Provider, CredentialRevision: 8,
			BindingFingerprint: fingerprint, RolloutPolicy: operations.RolloutPolicy{Rules: []operations.RolloutRule{}}})
	}
	if index == 0 {
		switch scenario {
		case "wrong-report-project":
			report.Binding.Project = "foreign"
		case "wrong-manifest-project":
			manifest.Project = "foreign"
		case "old-report-without-binding":
			report.Binding = nil
		case "old-report-without-profile-revision":
			report.Cases[0].ProfileRevision = 0
		case "different-profile-revision":
			report.Cases[0].ProfileRevision--
		}
	}
	manifestData := marshalReleasePreflightFixture(t, manifest)
	report.ManifestSHA256 = releaseSHA256(manifestData)
	f.policy.CloudPreflight[index].ManifestSHA256 = report.ManifestSHA256
	file.Manifest.SHA256 = report.ManifestSHA256
	writeReleaseFixture(t, f.root, file.Manifest.Path, manifestData)
	reportData := marshalReleasePreflightFixture(t, report)
	file.Report.SHA256 = releaseSHA256(reportData)
	writeReleaseFixture(t, f.root, file.Report.Path, reportData)
	return accounts
}
