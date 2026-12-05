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
	"with-cloud-manager/internal/provider/kubernetes"
)

const liveSiteStorageClassesFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_SITE_STORAGE_CLASSES_FIXTURE"

func TestAcceptanceLiveKubernetesSiteStorageClasses(t *testing.T) {
	fixture := loadLiveSiteInventoryFixture(t, liveSiteStorageClassesFixtureEnv)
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
	base, err := kubernetes.NewSite(profile.Config, profile.Site, profile.Name)
	if err != nil {
		t.Fatal(err)
	}
	defer base.CloseIdleConnections()
	if _, err := base.ReadClusterStorageClasses(t.Context(), scope, profile.IdentityUID); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("基础读取身份意外获得了 StorageClass 权限: %v", err)
	}
	objects, err := cloud.ProbeKubernetesSiteSnapshot(t.Context(), profile, scope, controller.StorageClassScheduleKind, nil)
	if err != nil || objects < 3 {
		t.Fatalf("真实 K3s 存储类预检失败: objects=%d err=%v", objects, err)
	}

	request := fmt.Sprintf(`{"kind":%q,"region":%q,"target_id":%q,"enabled":true,"interval_seconds":600}`,
		controller.StorageClassScheduleKind, profile.Site, profile.IdentityUID)
	schedulePath := projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", request, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{profile.Ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	publication := liveSiteSnapshotPath(profile, "storage-classes") + "&limit=100"
	page := readStorageClasses(t, api, publication, http.StatusOK)
	if page.Snapshot == "" || page.Total != objects {
		t.Fatalf("真实 K3s 未发布完整的存储类快照: %+v", page)
	}
	found := make(map[string]provider.ClusterStorageClass, len(page.Classes))
	for _, item := range page.Classes {
		found[item.Name] = item
	}
	if item := found["cmp-immediate-storage"]; !item.Default || item.ReclaimPolicy != "Delete" || item.VolumeBindingMode != "Immediate" ||
		item.AllowExpansion || item.TopologyLimited {
		t.Fatalf("真实 K3s 存储类的默认策略不匹配: %+v", item)
	}
	if item := found["cmp-retained-storage"]; !item.Default || item.ReclaimPolicy != "Retain" || item.VolumeBindingMode != "WaitForFirstConsumer" ||
		!item.AllowExpansion || !item.TopologyLimited {
		t.Fatalf("真实 K3s 存储类的显式策略不匹配: %+v", item)
	}
	if item := found["cmp-unspecified-storage"]; item.ReclaimPolicy != "unspecified" {
		t.Fatalf("真实 K3s 显式空回收策略被错误替换: %+v", item)
	}
	assertLiveSiteInventoryFreshness(t, api, []siteInventoryProbeSpec{{controller.StorageClassScheduleKind, 3}})
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(publication, "/finance/", "/shared/", 1),
		summaryAdmin, "", "", http.StatusNotFound)
	t.Logf("已验证 %s 的真实存储类策略、独立 RBAC 和项目快照", fixture.GitVersion)
}
