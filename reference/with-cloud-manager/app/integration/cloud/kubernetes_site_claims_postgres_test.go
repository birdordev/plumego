package cloudtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
)

const siteClaimsPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/claims?account=" + localKubeAccount + "&region=" + localKubeSite
const storageBearer = "fixture-dedicated-storage-reader"

func TestAcceptanceKubernetesSiteClaims(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-storage"
	const schedulePath = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	var fixture siteClaimsFixture
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, profilePath := saveLocalKubernetesFixture(t, ref, server)
	profile.StorageReader = filepath.Join(filepath.Dir(profilePath), "storage.json")
	reader := cloud.SiteNodeProfile{CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: storageBearer}
	saveWorkloadProfile(t, profile.StorageReader, reader)
	saveWorkloadProfile(t, profilePath, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, profilePath); err != nil {
			t.Fatal(err)
		}
	}

	const plan = `{"kind":"kubernetes-claims","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`
	scheduleResponse(t, api, http.MethodPost, strings.Replace(schedulePath, "/dev-kube/", "/tc/", 1), summaryAdmin, "", plan, http.StatusBadRequest)
	scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-cluster", 1), http.StatusBadRequest)
	readSiteClaimsPage(t, api, siteClaimsPath, summaryViewer, http.StatusNotFound)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	const freshness = projectBudgetRoot + "/governance/inventory-freshness?scope=site&account=dev-kube"
	var report inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, freshness, summaryViewer, "", "", http.StatusOK), &report)
	if len(report.Items) != 1 || report.Items[0].Kind != "kubernetes-claims" ||
		report.Items[0].TargetID != "anchor-uid" || report.Items[0].CompletedAt == nil || report.Items[0].State != "fresh" {
		t.Fatalf("站点新鲜度报表缺少已完成的存储计划: %+v", report)
	}

	first := readSiteClaimsPage(t, api, siteClaimsPath+"&limit=1", summaryViewer, http.StatusOK)
	if len(first.Claims) != 1 || first.Claims[0].Name != "cache" || first.Claims[0].Phase != "Pending" ||
		first.Claims[0].Volume != nil || first.Total != 2 || first.NextOffset != 1 || first.Snapshot == "" {
		t.Fatalf("等待绑定的 PVC 或分页不匹配: %+v", first)
	}
	nextPath := siteClaimsPath + "&offset=1&snapshot=" + first.Snapshot
	second := readSiteClaimsPage(t, api, nextPath, summaryViewer, http.StatusOK)
	if len(second.Claims) != 1 || second.Snapshot != first.Snapshot || second.NextOffset != 0 {
		t.Fatalf("PVC 下一页引用了错误的快照: %+v", second)
	}
	item := second.Claims[0]
	if item.Name != "data" || item.Volume == nil || !item.Volume.NodeBound || item.Volume.Name != "pv-data" ||
		item.Volume.ReclaimPolicy != "Retain" || item.RequestedStorage != "5Gi" || item.Capacity != "6Gi" || item.StorageClass != "local-path" {
		t.Fatalf("绑定的 K3s 本地卷摘要不完整: %+v", item)
	}
	readSiteClaimsPage(t, api, siteClaimsPath+"&offset=1", summaryViewer, http.StatusBadRequest)
	assertSiteClaimsCLI(t, api, first.Snapshot)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	readSiteClaimsPage(t, api, strings.Replace(siteClaimsPath, "/finance/", "/shared/", 1), summaryAdmin, http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, mode := range []string{"mixed-list-version", "unrelated-claim", "other-namespace", "pv-forbidden"} {
		run(mode, "failure")
		result := readSiteClaimsPage(t, api, nextPath, summaryViewer, http.StatusOK)
		if result.Snapshot != first.Snapshot || len(result.Claims) != 1 || result.Claims[0].Capacity != "6Gi" {
			t.Fatalf("失败的盘点替换了上次完整快照: %s", mode)
		}
	}
	run("expanded", "success")
	readSiteClaimsPage(t, api, nextPath, summaryViewer, http.StatusConflict)
	updated := readSiteClaimsPage(t, api, siteClaimsPath, summaryViewer, http.StatusOK)
	if updated.Snapshot == first.Snapshot || len(updated.Claims) != 2 || updated.Claims[1].Capacity != "8Gi" {
		t.Fatal("新一轮盘点未发布更新后的容量")
	}
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readSiteClaimsPage(t, api, siteClaimsPath, summaryViewer, http.StatusNotFound)
}

func readSiteClaimsPage(t *testing.T, api http.Handler, path, token string, status int) inventory.ClusterClaimsPage {
	t.Helper()
	result := scheduleResponse(t, api, http.MethodGet, path, token, "", "", status)
	for _, private := range []string{storageBearer, "/private/k3s-dir", "private-fixture-secret", "pv-unrelated"} {
		if strings.Contains(result.Body.String(), private) {
			t.Fatal("资产快照暴露了 Kubernetes 私有字段或越界卷")
		}
	}
	var data inventory.ClusterClaimsPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, result, &data)
	}
	return data
}

func assertSiteClaimsCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-claims", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"node_bound":true`) || strings.Contains(output.String(), `"name":"cache"`) {
		t.Fatalf("CLI 未读取指定的存储快照页: %v %s", err, &output)
	}
}

type siteClaimsFixture struct {
	mode atomic.Pointer[string]
}

func (f *siteClaimsFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+storageBearer {
		fixture := siteNodeFixture{}
		fixture.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("持久卷盘点发出了非只读请求")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	mode := ""
	if current := f.mode.Load(); current != nil {
		mode = *current
	}
	switch r.URL.Path {
	case "/api/v1/namespaces/anchor":
		writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "Namespace",
			"metadata": map[string]string{"uid": "anchor-uid", "name": "anchor"}})
	case "/api/v1/namespaces/allowed/persistentvolumeclaims":
		writeSiteClaimsFixturePage(t, w, r, mode)
	case "/api/v1/persistentvolumes/pv-data":
		writeSiteClaimsFixtureVolume(t, w, mode)
	default:
		t.Error("持久卷盘点访问了未授权的集合或未绑定的资源")
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeSiteClaimsFixturePage(t *testing.T, w http.ResponseWriter, r *http.Request, mode string) {
	t.Helper()
	version, next := "40", ""
	namespace, name, uid, phase, capacity := "allowed", "cache", "claim-cache", "Pending", ""
	volume := ""
	switch r.URL.Query().Get("continue") {
	case "":
		next, name, uid, phase, capacity, volume = "page+token", "data", "claim-data", "Bound", "6Gi", "pv-data"
		if mode == "expanded" {
			capacity = "8Gi"
		}
	case "page+token":
		if mode == "mixed-list-version" {
			version = "41"
		}
		if mode == "other-namespace" {
			namespace, volume, phase = "outside", "pv-unrelated", "Bound"
		}
	default:
		t.Error("Kubernetes 分页没有保留原始游标")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaimList",
		"metadata": map[string]string{"resourceVersion": version, "continue": next}, "items": []any{map[string]any{
			"metadata": map[string]any{"name": name, "uid": uid, "namespace": namespace, "resourceVersion": version,
				"annotations": map[string]string{"opaque": "private-fixture-secret"}},
			"spec": map[string]any{"storageClassName": "local-path", "volumeName": volume, "volumeMode": "Filesystem",
				"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": "5Gi"}}},
			"status": map[string]any{"phase": phase, "capacity": map[string]string{"storage": capacity}},
		}}})
}

func writeSiteClaimsFixtureVolume(t *testing.T, w http.ResponseWriter, mode string) {
	t.Helper()
	if mode == "pv-forbidden" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	uid := "claim-data"
	if mode == "unrelated-claim" {
		uid = "other-claim"
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolume",
		"metadata": map[string]string{"name": "pv-data", "uid": "volume-uid", "resourceVersion": "42"},
		"spec": map[string]any{
			"claimRef": map[string]string{"name": "data", "namespace": "allowed", "uid": uid},
			"hostPath": map[string]string{"path": "/private/k3s-dir"}, "persistentVolumeReclaimPolicy": "Retain",
		}, "status": map[string]string{"phase": "Bound"}})
}
