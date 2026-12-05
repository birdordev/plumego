package cloudtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
)

const liveSiteNetworkFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_SITE_NETWORK_POLICIES_FIXTURE"

func TestAcceptanceLiveKubernetesSiteNetworkPolicies(t *testing.T) {
	fixture := loadLiveSiteInventoryFixture(t, liveSiteNetworkFixtureEnv)
	profile := fixture.Profile
	db, api := setupBillingSummary(t)
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		fmt.Sprintf(`{"id":%q,"provider":"kubernetes-site","credential_ref":%q}`, localKubeAccount, profile.Ref), http.StatusCreated)
	for _, args := range [][]string{{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, profile.Site, "kubernetes-cluster"}} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	remote, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	scope := provider.Scope{Provider: provider.KubernetesSite, RemoteIdentity: remote, Region: profile.Site, Kind: provider.KubernetesCluster}
	objects, err := cloud.ProbeKubernetesSiteSnapshot(t.Context(), profile, scope, controller.NetworkPolicyScheduleKind, nil)
	if err != nil || objects != 2 {
		t.Fatalf("真实 K3s 网络策略预检失败: objects=%d err=%v", objects, err)
	}
	request := fmt.Sprintf(`{"kind":%q,"region":%q,"target_id":%q,"enabled":true,"interval_seconds":600}`,
		controller.NetworkPolicyScheduleKind, profile.Site, profile.IdentityUID)
	schedulePath := projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", request, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{profile.Ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	publication := liveSiteSnapshotPath(profile, "network-policies")
	page := readNetworkPolicies(t, api, publication, http.StatusOK)
	if page.Snapshot == "" || page.Total != 2 || len(page.Policies) != 2 || page.Policies[0].Namespace != liveKubernetesNamespace ||
		page.Policies[0].Ingress == nil || page.Policies[0].Egress == nil ||
		len(page.Policies[0].Ingress.Rules) != 0 || len(page.Policies[0].Egress.Rules) != 0 {
		t.Fatalf("真实 K3s 无法发布正确的隔离声明: %+v", page)
	}
	assertSelectiveNetworkPolicy(t, page.Policies[1], false)
	assertLiveSiteInventoryFreshness(t, api, []siteInventoryProbeSpec{{controller.NetworkPolicyScheduleKind, 2}})
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(publication, "/finance/", "/shared/", 1), summaryAdmin, "", "", http.StatusNotFound)
	t.Logf("已验证 %s 的授权范围、网络策略规则和项目快照", fixture.GitVersion)
}
