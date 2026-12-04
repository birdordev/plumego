package commands

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceReleaseVerifiesSiteSnapshotPreflight(t *testing.T) {
	for _, scenario := range []struct {
		name, issue string
	}{
		{name: "owned read-only site"},
		{name: "shared site", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "missing probe", issue: "cloud_preflight_cases_unverified"},
		{name: "omitted zero count", issue: "cloud_preflight_cases_unverified"},
		{name: "reordered probes", issue: "cloud_preflight_cases_unverified"},
		{name: "threshold not met", issue: "cloud_preflight_cases_unverified"},
		{name: "failure status", issue: "cloud_preflight_cases_unverified"},
		{name: "objects exceed reader limit", issue: "cloud_preflight_cases_unverified"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newReleaseGateFixture(t)
			f.policy.RequireAPIRevision = true
			f.headers = func(_ *http.Request, header http.Header) { header.Set(models.BuildRevisionHeader, f.policy.Revision) }
			entry := cloudPreflightCase{Name: "approved-site", Provider: provider.KubernetesSite, Account: "k3s", Region: "dev-local",
				CredentialRef: "sites/dev-k3s", ExpectedIdentity: "kubernetes-site:anchor-uid:dev-local",
				Kind: provider.KubernetesCluster, MinimumObjects: new(1), MaxRequests: 64,
				Kubernetes: &kubernetesSitePreflightSpec{GitVersion: kubernetesPreflightFixtureVersion, Namespaces: []string{"dev"},
					WorkloadProbe: preflightKubernetesList, MinimumWorkloads: new(0),
					InventoryProbes: []siteSnapshotPreflight{
						{Kind: controller.NamespacePolicyScheduleKind, MinimumObjects: new(0)},
						{Kind: controller.WorkloadPolicyScheduleKind, MinimumObjects: new(1)},
					},
				},
			}
			manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: f.policy.Tenant, Project: f.policy.Project, Cases: []cloudPreflightCase{entry}})
			observed := []siteSnapshotPreflightResult{
				{Kind: controller.NamespacePolicyScheduleKind, Objects: new(0)},
				{Kind: controller.WorkloadPolicyScheduleKind, Objects: new(1)},
			}
			switch scenario.name {
			case "missing probe":
				observed = observed[:1]
			case "omitted zero count":
				observed[0].Objects = nil
			case "reordered probes":
				observed[0], observed[1] = observed[1], observed[0]
			case "threshold not met":
				observed[1].Objects = new(0)
			case "failure status":
				observed[0].Issue = "unauthorized"
			case "objects exceed reader limit":
				observed[1].Objects = new(provider.MaxClusterWorkloadPolicies + 1)
			}
			result := cloudPreflightResult{Name: entry.Name, Provider: entry.Provider, Region: entry.Region, Kind: entry.Kind,
				MinimumObjects: 1, MaxRequests: 64, Requests: 28, Pages: 1, Objects: 1, ProfileRevision: 2, Completed: true, Passed: true,
				Kubernetes: &kubernetesSitePreflightResult{GitVersion: entry.Kubernetes.GitVersion, NamespaceCount: 1, WorkloadProbe: preflightKubernetesList,
					Workloads: 0, InventoryProbes: observed}}
			recovery := &dbschema.OperationRecoveryState{}
			report := cloudPreflightReport{Version: 1, ManifestSHA256: releaseSHA256(manifest), BuildRevision: f.policy.Revision,
				StartedAt: f.policy.From, FinishedAt: f.policy.From.Add(time.Minute), Passed: true, Cases: []cloudPreflightResult{result},
				Binding: &cloudPreflightProjectBinding{Tenant: f.policy.Tenant, Project: f.policy.Project,
					Revisions: map[string]int64{entry.Account: 2}, Recovery: recovery}}
			writeInventoryPreflightArchive(t, &f, manifest, report)

			fingerprint := identity.CloudAccountBinding{Provider: entry.Provider, RemoteIdentity: entry.ExpectedIdentity, CredentialRef: entry.CredentialRef}.Fingerprint()
			f.additionalRead = func(r *http.Request) any {
				if !strings.HasSuffix(r.URL.Path, "/"+accounts.PreflightBindingsPath) {
					return nil
				}
				if r.URL.RawQuery != "account="+entry.Account {
					t.Errorf("实时核验请求扩大了范围: %s", r.URL.RawQuery)
				}
				return identity.ProjectAccountBindingEvidence{Tenant: f.policy.Tenant, Project: f.policy.Project, AsOf: f.policy.Until,
					Recovery: recovery, Accounts: []identity.CloudAccountBindingEvidence{{
						Account: entry.Account, Provider: entry.Provider, CredentialRevision: 2, Mode: "read_only",
						BindingFingerprint: fingerprint, Owned: scenario.name != "shared site",
					}}}
			}
			got, err := f.run(t, serveReleaseFixture(t, f, nil), nil, nil)
			passed := scenario.issue == ""
			if (err == nil) != passed || got.Passed != passed || len(got.CloudPreflight) != 1 ||
				got.CloudPreflight[0].Passed != passed || got.CloudPreflight[0].Issue != scenario.issue {
				t.Fatalf("签名预检结果不匹配: %+v (%v)", got.CloudPreflight, err)
			}
		})
	}
}

func TestSiteSnapshotPreflightManifestRejectsInvalidProbes(t *testing.T) {
	cases := []struct {
		name   string
		probes []siteSnapshotPreflight
	}{
		{name: "unknown kind", probes: []siteSnapshotPreflight{{Kind: provider.Instance, MinimumObjects: new(0)}}},
		{name: "missing required count", probes: []siteSnapshotPreflight{{Kind: controller.NodeScheduleKind}}},
		{name: "unreachable count", probes: []siteSnapshotPreflight{{Kind: controller.NodeScheduleKind, MinimumObjects: new(provider.MaxClusterNodes + 1)}}},
		{name: "negative count", probes: []siteSnapshotPreflight{{Kind: controller.NodeScheduleKind, MinimumObjects: new(-1)}}},
		{name: "duplicate kind", probes: []siteSnapshotPreflight{
			{Kind: controller.NodeScheduleKind, MinimumObjects: new(0)}, {Kind: controller.NodeScheduleKind, MinimumObjects: new(1)},
		}},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			entry := cloudPreflightCase{Name: "approved-site", Provider: provider.KubernetesSite, Account: "k3s", Region: "dev-local",
				CredentialRef: "sites/dev-k3s", ExpectedIdentity: "kubernetes-site:anchor-uid:dev-local", Kind: provider.KubernetesCluster,
				MinimumObjects: new(1), MaxRequests: 64, Kubernetes: &kubernetesSitePreflightSpec{
					GitVersion: kubernetesPreflightFixtureVersion, Namespaces: []string{"dev"}, WorkloadProbe: preflightKubernetesList,
					MinimumWorkloads: new(0), InventoryProbes: scenario.probes,
				}}
			manifest := marshalReleasePreflightFixture(t, cloudPreflightManifest{Version: 3, Tenant: "tenant", Project: "project",
				Cases: []cloudPreflightCase{entry}})
			if _, err := readCloudPreflightManifest(manifest); err == nil {
				t.Fatal("预检接受了无效的专项清单")
			}
		})
	}
}
