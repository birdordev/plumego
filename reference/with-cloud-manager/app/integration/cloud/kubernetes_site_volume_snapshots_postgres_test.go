package cloudtest

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const siteVolumeSnapshotsPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/volume-snapshots?account=" + localKubeAccount + "&region=" + localKubeSite

func TestAcceptanceKubernetesSiteVolumeSnapshots(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-volume-snapshots"
	var fixture volumeSnapshotFixture
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	profile, path := saveLocalKubernetesFixture(t, ref, upstream)
	profile.VolumeSnapshotReader = filepath.Join(filepath.Dir(path), "volume-snapshot-reader.json")
	saveWorkloadProfile(t, profile.VolumeSnapshotReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: volumeSnapshotBearer,
	})
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	const schedules = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	plan := fmt.Sprintf(`{"kind":%q,"region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`, controller.VolumeSnapshotScheduleKind)
	readVolumeSnapshots(t, api, siteVolumeSnapshotsPath, http.StatusNotFound)
	scheduleResponse(t, api, http.MethodPost, schedules, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-anchor", 1), http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedules, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")

	const cursor = "&offset=1&snapshot="
	first := readVolumeSnapshots(t, api, siteVolumeSnapshotsPath+"&limit=1", http.StatusOK)
	if first.Total != 6 || first.NextOffset != 1 || len(first.Snapshots) != 1 || first.Snapshot == "" {
		t.Fatalf("卷快照首页错误: %+v", first)
	}
	item := first.Snapshots[0]
	if item.Name != "a-ready" || item.State != provider.VolumeSnapshotReady || item.RestoreSize != "4Gi" ||
		item.SourceClaim != "source" || item.SnapshotClass != "retained-class" || item.Content == nil || item.Content.DeletionPolicy != "Delete" {
		t.Fatalf("动态卷快照的就绪证据不匹配: %+v", item)
	}
	second := readVolumeSnapshots(t, api, siteVolumeSnapshotsPath+cursor+first.Snapshot, http.StatusOK)
	assertVolumeSnapshotStates(t, second.Snapshots,
		provider.VolumeSnapshotBindingUnverified, provider.VolumeSnapshotError, provider.VolumeSnapshotDeleting,
		provider.VolumeSnapshotPending, provider.VolumeSnapshotReady)
	if second.Snapshots[0].Content != nil || second.Snapshots[2].Content != nil || second.Snapshots[4].Content == nil ||
		second.Snapshots[4].Content.DeletionPolicy != "Retain" {
		t.Fatalf("未核验内容被暴露或导入快照绑定未展示: %+v", second.Snapshots)
	}
	assertVolumeSnapshotCLI(t, api, first.Snapshot)
	assertLiveSiteInventoryFreshness(t, api, []siteInventoryProbeSpec{{controller.VolumeSnapshotScheduleKind, 6}})
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(siteVolumeSnapshotsPath, "/finance/", "/shared/", 1),
		summaryAdmin, "", "", http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, mode := range []string{"forbidden-content", "absent-crd", "revision-drift"} {
		run(mode, "failure")
		if got := readVolumeSnapshots(t, api, siteVolumeSnapshotsPath+cursor+first.Snapshot, http.StatusOK); got.Snapshot != first.Snapshot {
			t.Fatalf("失败检测替换了上一次完整卷快照盘点: %s", mode)
		}
	}
	for mode, state := range map[string]string{
		"content-changed": provider.VolumeSnapshotPending, "missing-content": provider.VolumeSnapshotBindingUnverified,
		"stale-uid": provider.VolumeSnapshotBindingUnverified, "missing-handle": provider.VolumeSnapshotPending,
	} {
		run(mode, "success")
		readVolumeSnapshots(t, api, siteVolumeSnapshotsPath+cursor+first.Snapshot, http.StatusConflict)
		updated := readVolumeSnapshots(t, api, siteVolumeSnapshotsPath, http.StatusOK)
		if len(updated.Snapshots) != 6 || updated.Snapshots[0].State != state ||
			mode == "content-changed" && updated.Snapshots[5].State != provider.VolumeSnapshotBindingUnverified {
			t.Fatalf("远端状态变化未正确降级: %s %+v", mode, updated)
		}
	}
	run("empty", "success")
	empty := readVolumeSnapshots(t, api, siteVolumeSnapshotsPath, http.StatusOK)
	if empty.Snapshots == nil || len(empty.Snapshots) != 0 || empty.Total != 0 {
		t.Fatalf("空卷快照列表未发布为完整快照: %+v", empty)
	}
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readVolumeSnapshots(t, api, siteVolumeSnapshotsPath, http.StatusNotFound)
}

func readVolumeSnapshots(t *testing.T, api http.Handler, path string, status int) inventory.ClusterVolumeSnapshotsPage {
	t.Helper()
	reply := scheduleResponse(t, api, http.MethodGet, path, summaryViewer, "", "", status)
	for _, private := range []string{volumeSnapshotBearer, volumeSnapshotPrivate, "unexpected-handle-private"} {
		if strings.Contains(reply.Body.String(), private) {
			t.Fatal("项目卷快照响应包含上游私有字段")
		}
	}
	var page inventory.ClusterVolumeSnapshotsPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, reply, &page)
	}
	return page
}

func assertVolumeSnapshotStates(t *testing.T, items []provider.ClusterVolumeSnapshot, expected ...string) {
	t.Helper()
	if len(items) != len(expected) {
		t.Fatalf("卷快照数量不匹配: %+v", items)
	}
	for i, state := range expected {
		if items[i].State != state {
			t.Fatalf("卷快照 %s 状态错误: got %s want %s", items[i].Name, items[i].State, state)
		}
	}
}

func assertVolumeSnapshotCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-volume-snapshots", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"name":"b-mismatch"`) || strings.Contains(output.String(), `"name":"a-ready"`) {
		t.Fatalf("CLI 未返回指定卷快照页: %s", &output)
	}
}
