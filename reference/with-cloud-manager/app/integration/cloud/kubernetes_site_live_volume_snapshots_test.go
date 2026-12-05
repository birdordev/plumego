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

const liveSiteVolumeSnapshotsFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_SITE_VOLUME_SNAPSHOTS_FIXTURE"

func TestAcceptanceLiveKubernetesSiteVolumeSnapshots(t *testing.T) {
	fixture := loadLiveSiteInventoryFixture(t, liveSiteVolumeSnapshotsFixtureEnv)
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
	if _, err := base.ReadClusterVolumeSnapshots(t.Context(), scope, profile.IdentityUID); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("基础读取身份意外获得了卷快照权限: %v", err)
	}
	objects, err := cloud.ProbeKubernetesSiteSnapshot(t.Context(), profile, scope, controller.VolumeSnapshotScheduleKind, nil)
	if err != nil || objects != 3 {
		t.Fatalf("真实 CSI CRD 读取预检失败: objects=%d err=%v", objects, err)
	}

	request := fmt.Sprintf(`{"kind":%q,"region":%q,"target_id":%q,"enabled":true,"interval_seconds":600}`,
		controller.VolumeSnapshotScheduleKind, profile.Site, profile.IdentityUID)
	schedulePath := projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", request, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{profile.Ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	publication := liveSiteSnapshotPath(profile, "volume-snapshots")
	page := readVolumeSnapshots(t, api, publication, http.StatusOK)
	if page.Snapshot == "" || page.Total != objects {
		t.Fatalf("真实 K3s 未发布完整卷快照盘点: %+v", page)
	}
	assertVolumeSnapshotStates(t, page.Snapshots, provider.VolumeSnapshotPending, provider.VolumeSnapshotReady, provider.VolumeSnapshotBindingUnverified)
	if item := page.Snapshots[0]; item.Name != "cmp-dynamic-snapshot" || item.SourceClaim != "fixture-unbound-claim" || item.Content != nil {
		t.Fatalf("等待中的快照状态不匹配: %+v", item)
	}
	if item := page.Snapshots[1]; item.Name != "cmp-seeded-snapshot" || item.RestoreSize != "4294967296" || item.Content == nil ||
		item.Content.Name != "cmp-seeded-content" || item.Content.Driver != "test.csi.example" || item.Content.DeletionPolicy != "Retain" {
		t.Fatalf("真实 CRD 保存的快照状态和绑定未正确投影: %+v", item)
	}
	if item := page.Snapshots[2]; item.Name != "cmp-unverified-snapshot" || item.Content != nil {
		t.Fatalf("真实 API 上的交叉绑定未被隔离: %+v", item)
	}
	assertLiveSiteInventoryFreshness(t, api, []siteInventoryProbeSpec{{controller.VolumeSnapshotScheduleKind, 3}})
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(publication, "/finance/", "/shared/", 1), summaryAdmin, "", "", http.StatusNotFound)
	t.Logf("已验证 %s 的真实 CSI CRD、独立 RBAC 和快照内容绑定", fixture.GitVersion)
}
