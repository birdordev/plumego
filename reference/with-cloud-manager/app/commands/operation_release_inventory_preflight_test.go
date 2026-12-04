package commands

import (
	"slices"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestReleasePreflightMixedBindingSnapshots(t *testing.T) {
	manifest := cloudPreflightManifest{Version: 3, Tenant: "lab", Project: "compute", Cases: []cloudPreflightCase{
		{Account: "cloud", Provider: provider.TencentCVM, CredentialRef: "cloud-profile", ExpectedIdentity: "100000000001"},
		{Account: "site", Provider: provider.Redfish, CredentialRef: "site-profile", ExpectedIdentity: fixtureRedfishUUID},
	}}
	fingerprint := func(entry cloudPreflightCase) string {
		return (identity.CloudAccountBinding{Provider: entry.Provider, CredentialRef: entry.CredentialRef, RemoteIdentity: entry.ExpectedIdentity}).Fingerprint()
	}
	windowEnd := time.Date(2026, 3, 7, 0, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name   string
		change func(*operations.ProjectRolloutSnapshot, *identity.ProjectAccountBindingEvidence)
	}{
		{name: "same recovery and current bindings"},
		{name: "legacy rollout fingerprint missing", change: func(r *operations.ProjectRolloutSnapshot, _ *identity.ProjectAccountBindingEvidence) {
			r.Accounts[0].BindingFingerprint = ""
		}},
		{name: "site fingerprint mismatch", change: func(_ *operations.ProjectRolloutSnapshot, site *identity.ProjectAccountBindingEvidence) {
			site.Accounts[0].BindingFingerprint = "different"
		}},
		{name: "recovery generation differs", change: func(_ *operations.ProjectRolloutSnapshot, site *identity.ProjectAccountBindingEvidence) {
			site.Recovery = &dbschema.OperationRecoveryState{Generation: 1, Frozen: true}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := cloudPreflightProjectBinding{Tenant: "lab", Project: "compute", Revisions: map[string]int64{"cloud": 1, "site": 2},
				Recovery: &dbschema.OperationRecoveryState{}}
			rollout := operations.ProjectRolloutSnapshot{AsOf: windowEnd.Add(time.Second), Recovery: report.Recovery,
				Accounts: []operations.AccountRollout{{Account: "cloud", Provider: provider.TencentCVM, CredentialRevision: 1,
					BindingFingerprint: fingerprint(manifest.Cases[0])}}}
			inventory := identity.ProjectAccountBindingEvidence{AsOf: rollout.AsOf, Recovery: report.Recovery,
				Accounts: []identity.CloudAccountBindingEvidence{{Account: "site", Provider: provider.Redfish, Mode: "read_only",
					CredentialRevision: 2, BindingFingerprint: fingerprint(manifest.Cases[1])}}}
			if test.change != nil {
				test.change(&rollout, &inventory)
			}
			readers := releasePreflightBindingReaders{
				rollout: func() *operations.ProjectRolloutSnapshot { return &rollout },
				inventory: func(accounts []string, minimum time.Time) *identity.ProjectAccountBindingEvidence {
					if !slices.Equal(accounts, []string{"site"}) || !minimum.Equal(rollout.AsOf) {
						t.Fatalf("unexpected inventory read scope: %v at %v", accounts, minimum)
					}
					return &inventory
				},
			}
			if result := readers.verify(manifest, &report, windowEnd, false); (result != nil) != (test.change == nil) {
				t.Fatalf("unexpected binding result: %+v", result)
			}
		})
	}
}
