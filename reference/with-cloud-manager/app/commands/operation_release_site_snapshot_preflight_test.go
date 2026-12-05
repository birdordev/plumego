package commands

import (
	"bytes"
	"net/http"
	"strings"
	"sync/atomic"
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
	t.Parallel()
	for _, scenario := range []struct {
		name, issue, finalIssue string
		change                  func(*identity.ProjectAccountBindingEvidence)
	}{
		{name: "owned read-only site"},
		{name: "credential rotation", finalIssue: "cloud_preflight_binding_snapshot_changed", change: func(snapshot *identity.ProjectAccountBindingEvidence) {
			snapshot.Accounts[0].CredentialRevision++
		}},
		{name: "ownership changed", finalIssue: "cloud_preflight_binding_snapshot_changed", change: func(snapshot *identity.ProjectAccountBindingEvidence) {
			snapshot.Accounts[0].Owned = false
		}},
		{name: "access mode changed", finalIssue: "cloud_preflight_binding_snapshot_changed", change: func(snapshot *identity.ProjectAccountBindingEvidence) {
			snapshot.Accounts[0].Mode = "write_enabled"
		}},
		{name: "fingerprint changed", finalIssue: "cloud_preflight_binding_snapshot_changed", change: func(snapshot *identity.ProjectAccountBindingEvidence) {
			snapshot.Accounts[0].BindingFingerprint = strings.Repeat("a", 64)
		}},
		{name: "recovery frozen", finalIssue: "cloud_preflight_binding_snapshot_changed", change: func(snapshot *identity.ProjectAccountBindingEvidence) {
			snapshot.Recovery = &dbschema.OperationRecoveryState{Generation: 1, Frozen: true}
		}},
		{name: "snapshot older than first read", finalIssue: "cloud_preflight_binding_snapshot_unverified", change: func(snapshot *identity.ProjectAccountBindingEvidence) {
			snapshot.AsOf = snapshot.AsOf.Add(-time.Second)
		}},
		{name: "authorization withdrawn", finalIssue: "cloud_preflight_binding_snapshot_unverified"},
		{name: "shared site", issue: "cloud_preflight_account_bindings_unverified"},
		{name: "missing probe", issue: "cloud_preflight_cases_unverified"},
		{name: "omitted zero count", issue: "cloud_preflight_cases_unverified"},
		{name: "reordered probes", issue: "cloud_preflight_cases_unverified"},
		{name: "threshold not met", issue: "cloud_preflight_cases_unverified"},
		{name: "failure status", issue: "cloud_preflight_cases_unverified"},
		{name: "objects exceed reader limit", issue: "cloud_preflight_cases_unverified"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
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
			var reads atomic.Int32
			f.additionalRead = func(r *http.Request) any {
				if !strings.HasSuffix(r.URL.Path, "/"+accounts.PreflightBindingsPath) {
					return nil
				}
				if r.URL.RawQuery != "account="+entry.Account {
					t.Errorf("实时核验请求扩大了范围: %s", r.URL.RawQuery)
				}
				snapshot := identity.ProjectAccountBindingEvidence{Tenant: f.policy.Tenant, Project: f.policy.Project, AsOf: f.policy.Until,
					Recovery: recovery, Accounts: []identity.CloudAccountBindingEvidence{{
						Account: entry.Account, Provider: entry.Provider, CredentialRevision: 2, Mode: "read_only",
						BindingFingerprint: fingerprint, Owned: scenario.name != "shared site",
					}}}
				if reads.Add(1) == 2 && scenario.change != nil {
					scenario.change(&snapshot)
				}
				return snapshot
			}
			wire := func(r *http.Request, data any) (int, any) {
				if scenario.name == "authorization withdrawn" && reads.Load() == 2 && strings.HasSuffix(r.URL.Path, "/"+accounts.PreflightBindingsPath) {
					return http.StatusForbidden, nil
				}
				return http.StatusOK, data
			}
			server := serveReleaseFixture(t, f, wire)
			got, err := f.run(t, server, nil, nil)
			initiallyPassed := scenario.issue == ""
			passed := initiallyPassed && scenario.finalIssue == ""
			if (err == nil) != passed || got.Passed != passed || len(got.CloudPreflight) != 1 ||
				got.CloudPreflight[0].Passed != initiallyPassed || got.CloudPreflight[0].Issue != scenario.issue ||
				got.PreflightBindingSnapshotIssue != scenario.finalIssue {
				t.Fatalf("签名预检结果不匹配: %+v，最终核验 %q (%v)", got.CloudPreflight, got.PreflightBindingSnapshotIssue, err)
			}
			if initiallyPassed && reads.Load() != 2 {
				t.Fatalf("账号绑定读取次数为 %d，预期 2", reads.Load())
			}
			if scenario.name == "owned read-only site" || scenario.name == "credential rotation" {
				reads.Store(0)
				_, policyPath, _ := prepareReleaseFixturePolicy(t, instanceLifecycleFixture{releaseGateFixture: f}, server)
				selection := releaseLifecycleSelection(f.records)
				selection.CloudPreflight = f.cloudPreflight
				var draft bytes.Buffer
				err := runReleaseSelection(t, server, f.root, policyPath, selection, &draft)
				if passed {
					if err != nil || draft.Len() == 0 || reads.Load() != 2 {
						t.Fatalf("预检稳定时应生成待签名草稿，错误 %v，读取 %d 次", err, reads.Load())
					}
				} else if err == nil || !strings.Contains(err.Error(), scenario.finalIssue) || draft.Len() != 0 || reads.Load() != 2 {
					t.Fatalf("过期预检应阻止生成待签名草稿，错误 %v，读取 %d 次", err, reads.Load())
				}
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
