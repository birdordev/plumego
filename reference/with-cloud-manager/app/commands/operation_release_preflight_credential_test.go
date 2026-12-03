package commands

import (
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestOperationReleaseVerifiesPreflightCredentialRejection(t *testing.T) {
	for _, tc := range []struct {
		name, issue string
		edit        func(*cloudPreflightReport, *operations.ProjectRolloutSnapshot)
	}{
		{"complete", "", nil},
		{"omitted", "cloud_preflight_cases_unverified", func(r *cloudPreflightReport, _ *operations.ProjectRolloutSnapshot) {
			r.Cases[0].CredentialRejection = nil
		}},
		{"different-credential", "cloud_preflight_cases_unverified", func(r *cloudPreflightReport, _ *operations.ProjectRolloutSnapshot) {
			r.Cases[0].CredentialRejection.CredentialCase = "unapproved"
		}},
		{"multiple-identity-requests", "cloud_preflight_cases_unverified", func(r *cloudPreflightReport, _ *operations.ProjectRolloutSnapshot) {
			r.Cases[0].CredentialRejection.IdentityRequests++
		}},
		{"generic-denial", "cloud_preflight_cases_unverified", func(r *cloudPreflightReport, _ *operations.ProjectRolloutSnapshot) {
			r.Cases[0].CredentialRejection.Passed = false
			r.Cases[0].CredentialRejection.Issue = "identity_mismatch_unverified"
		}},
		{"surplus-probe", "cloud_preflight_cases_unverified", func(r *cloudPreflightReport, _ *operations.ProjectRolloutSnapshot) {
			r.Cases[1].CredentialRejection = r.Cases[0].CredentialRejection
		}},
		{"alternate-rotated", "cloud_preflight_account_bindings_unverified", func(_ *cloudPreflightReport, s *operations.ProjectRolloutSnapshot) {
			s.Accounts[1].CredentialRevision++
		}},
		{"legacy-binding", "cloud_preflight_account_bindings_unverified", func(_ *cloudPreflightReport, s *operations.ProjectRolloutSnapshot) {
			for i := range s.Accounts {
				s.Accounts[i].BindingFingerprint = ""
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			manifest, report, rollout := fixturePreflightCredentialRejection(f.policy)
			if tc.edit != nil {
				tc.edit(&report, &rollout)
			}
			f.rollout = &rollout
			raw := marshalReleasePreflightFixture(t, manifest)
			report.ManifestSHA256 = releaseSHA256(raw)
			signedReport := marshalReleasePreflightFixture(t, report)
			const name = "credential-isolation"
			writeReleaseFixture(t, f.root, "preflight-manifest.json", raw)
			writeReleaseFixture(t, f.root, "preflight-report.json", signedReport)
			f.policy.CloudPreflight = []releaseCloudPreflightPolicy{{Name: name, ManifestSHA256: report.ManifestSHA256}}
			f.cloudPreflight = []releaseCloudPreflightArchive{{Name: name,
				Manifest: releaseArtifact{Path: "preflight-manifest.json", SHA256: report.ManifestSHA256},
				Report:   releaseArtifact{Path: "preflight-report.json", SHA256: releaseSHA256(signedReport)}}}
			got, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || got.Passed != passed || len(got.CloudPreflight) != 1 ||
				got.CloudPreflight[0].Issue != tc.issue || got.CloudPreflight[0].Passed != passed {
				t.Fatalf("got preflight %+v, error: %v", got.CloudPreflight, err)
			}
		})
	}
}

func fixturePreflightCredentialRejection(policy operationReleasePolicy) (cloudPreflightManifest, cloudPreflightReport, operations.ProjectRolloutSnapshot) {
	minimum := 1
	primary := cloudPreflightCase{Name: "primary", Account: "account-a", Provider: provider.TencentCVM, CredentialRef: "private-a",
		ExpectedIdentity: "100000000001", Region: "ap-guangzhou", Kind: provider.Instance, MinimumObjects: &minimum, MaxRequests: 2,
		MismatchedCredentialCase: "alternate"}
	alternate := primary
	alternate.Name, alternate.Account, alternate.CredentialRef, alternate.ExpectedIdentity =
		"alternate", "account-b", "private-b", "100000000002"
	alternate.MismatchedCredentialCase = ""
	cases := []cloudPreflightCase{primary, alternate}
	manifest := cloudPreflightManifest{Version: 3, Tenant: policy.Tenant, Project: policy.Project, Cases: cases}
	report := cloudPreflightReport{Version: 1, BuildRevision: policy.Revision, StartedAt: policy.From,
		FinishedAt: policy.From.Add(time.Second), Passed: true, Binding: &cloudPreflightProjectBinding{
			Tenant: policy.Tenant, Project: policy.Project, Revisions: map[string]int64{},
		}}
	rollout := operations.ProjectRolloutSnapshot{Tenant: policy.Tenant, Project: policy.Project, AsOf: policy.Until,
		Recovery: &dbschema.OperationRecoveryState{}}
	for _, entry := range cases {
		report.Cases = append(report.Cases, cloudPreflightResult{Name: entry.Name, Provider: entry.Provider, Region: entry.Region, Kind: entry.Kind,
			Requests: 2, MaxRequests: 2, Pages: 1, Objects: 1, MinimumObjects: 1, Completed: true, Passed: true, ProfileRevision: 8})
		report.Binding.Revisions[entry.Account] = 8
		binding := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}
		rollout.Accounts = append(rollout.Accounts, operations.AccountRollout{Account: entry.Account, Provider: entry.Provider,
			CredentialRevision: 8, BindingFingerprint: binding.Fingerprint(), RolloutPolicy: operations.RolloutPolicy{Rules: []operations.RolloutRule{}}})
	}
	report.Cases[0].CredentialRejection = &cloudPreflightCredentialRejection{CredentialCase: alternate.Name, IdentityRequests: 1, Passed: true}
	return manifest, report, rollout
}
