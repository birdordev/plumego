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

func TestAcceptanceReleaseVerifiesKubernetesSitePreflight(t *testing.T) {
	for _, tc := range []struct{ name, issue string }{
		{name: "approved"},
		{name: "wrong version", issue: "cloud_preflight_cases_unverified"},
		{name: "list instead of watch", issue: "cloud_preflight_cases_unverified"},
		{name: "missing workload report", issue: "cloud_preflight_cases_unverified"},
		{name: "stale profile revision", issue: "cloud_preflight_profile_revisions_unverified"},
		{name: "missing fingerprint", issue: "cloud_preflight_account_bindings_unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			entry := cloudPreflightCase{Name: "approved-site", Provider: provider.KubernetesSite, Account: "dev-k3s", Region: "dev-local",
				CredentialRef: "sites/dev-k3s", ExpectedIdentity: "kubernetes-site:anchor-uid:dev-local", Kind: provider.KubernetesCluster,
				MinimumObjects: new(1), MaxRequests: 32, Kubernetes: &kubernetesSitePreflightSpec{GitVersion: kubernetesPreflightFixtureVersion,
					Namespaces: []string{"approved"}, WorkloadProbe: "watch", MinimumWorkloads: new(1)}}
			manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: f.policy.Tenant, Project: f.policy.Project,
				Cases: []cloudPreflightCase{entry}})
			digest := releaseSHA256(manifest)
			fingerprint := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}.Fingerprint()
			result := cloudPreflightResult{Name: entry.Name, Provider: entry.Provider, Region: entry.Region, Kind: entry.Kind,
				MinimumObjects: 1, MaxRequests: 32, Requests: 18, Pages: 1, Objects: 1, Completed: true, Passed: true, ProfileRevision: 2,
				Kubernetes: &kubernetesSitePreflightResult{GitVersion: entry.Kubernetes.GitVersion, NamespaceCount: 1, WorkloadProbe: "watch", Workloads: 1}}
			switch tc.name {
			case "wrong version":
				result.Kubernetes.GitVersion = "v1.36.0"
			case "list instead of watch":
				result.Kubernetes.WorkloadProbe = "list"
			case "missing workload report":
				result.Kubernetes = nil
			case "stale profile revision":
				result.ProfileRevision--
			case "missing fingerprint":
				fingerprint = ""
			}
			f.rollout = &operations.ProjectRolloutSnapshot{Tenant: f.policy.Tenant, Project: f.policy.Project, AsOf: f.policy.Until,
				Recovery: &dbschema.OperationRecoveryState{}, Accounts: []operations.AccountRollout{{Account: entry.Account,
					Provider: entry.Provider, CredentialRevision: 2, BindingFingerprint: fingerprint,
					RolloutPolicy: operations.RolloutPolicy{Rules: []operations.RolloutRule{}}}}}
			data := marshalReleasePreflightFixture(t, cloudPreflightReport{Version: 1, ManifestSHA256: digest, BuildRevision: f.policy.Revision,
				StartedAt: f.policy.From, FinishedAt: f.policy.From.Add(time.Minute), Passed: true, Cases: []cloudPreflightResult{result},
				Binding: &cloudPreflightProjectBinding{Tenant: f.policy.Tenant, Project: f.policy.Project, Revisions: map[string]int64{entry.Account: 2}}})
			writeReleaseFixture(t, f.root, "kubernetes-site.json", manifest)
			writeReleaseFixture(t, f.root, "kubernetes-report.json", data)
			f.policy.CloudPreflight = []releaseCloudPreflightPolicy{{Name: "kubernetes", ManifestSHA256: digest}}
			f.cloudPreflight = []releaseCloudPreflightArchive{{Name: "kubernetes", Manifest: releaseArtifact{Path: "kubernetes-site.json", SHA256: digest},
				Report: releaseArtifact{Path: "kubernetes-report.json", SHA256: releaseSHA256(data)}}}
			report, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			passed := tc.issue == ""
			if (err == nil) != passed || report.Passed != passed || len(report.CloudPreflight) != 1 ||
				report.CloudPreflight[0].Passed != passed || report.CloudPreflight[0].Issue != tc.issue {
				t.Fatalf("signed Kubernetes preflight = %+v (%v)", report.CloudPreflight, err)
			}
		})
	}
}
