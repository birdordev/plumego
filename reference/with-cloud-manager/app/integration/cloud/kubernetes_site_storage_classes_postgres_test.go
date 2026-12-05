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
)

const siteStorageClassesPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/storage-classes?account=" + localKubeAccount + "&region=" + localKubeSite

func TestAcceptanceKubernetesSiteStorageClasses(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-storage-classes"
	var fixture storageClassFixture
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	profile, path := saveLocalKubernetesFixture(t, ref, upstream)
	profile.StorageClassReader = filepath.Join(filepath.Dir(path), "storage-class-reader.json")
	saveWorkloadProfile(t, profile.StorageClassReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: storageClassBearer,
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
	plan := fmt.Sprintf(`{"kind":%q,"region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`, controller.StorageClassScheduleKind)
	readStorageClasses(t, api, siteStorageClassesPath, http.StatusNotFound)
	scheduleResponse(t, api, http.MethodPost, schedules, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-anchor", 1), http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedules, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")

	first := readStorageClasses(t, api, siteStorageClassesPath+"&limit=1", http.StatusOK)
	if first.Total != 2 || first.NextOffset != 1 || len(first.Classes) != 1 || first.Snapshot == "" {
		t.Fatalf("存储类首页错误: %+v", first)
	}
	immediate := first.Classes[0]
	if immediate.Name != "a-immediate" || immediate.Provisioner != "driver.example.test" || !immediate.Default ||
		immediate.ReclaimPolicy != "Delete" || immediate.VolumeBindingMode != "Immediate" || immediate.AllowExpansion || immediate.TopologyLimited {
		t.Fatalf("缺省存储类策略错误: %+v", immediate)
	}
	const cursor = "&offset=1&snapshot="
	second := readStorageClasses(t, api, siteStorageClassesPath+cursor+first.Snapshot, http.StatusOK)
	if len(second.Classes) != 1 || second.NextOffset != 0 {
		t.Fatalf("存储类第二页错误: %+v", second)
	}
	retained := second.Classes[0]
	if retained.Name != "z-retained" || retained.ReclaimPolicy != "Retain" || retained.VolumeBindingMode != "WaitForFirstConsumer" ||
		!retained.Default || !retained.AllowExpansion || !retained.TopologyLimited {
		t.Fatalf("显式存储类策略错误: %+v", retained)
	}
	readStorageClasses(t, api, siteStorageClassesPath+"&offset=1", http.StatusBadRequest)
	assertLiveSiteInventoryFreshness(t, api, []siteInventoryProbeSpec{{controller.StorageClassScheduleKind, 2}})
	assertStorageClassCLI(t, api, first.Snapshot)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(siteStorageClassesPath, "/finance/", "/shared/", 1),
		summaryAdmin, "", "", http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, fault := range []string{"forbidden", "namespaced", "revision-drift", "duplicate", "invalid-policy"} {
		run(fault, "failure")
		if got := readStorageClasses(t, api, siteStorageClassesPath+cursor+first.Snapshot, http.StatusOK); got.Snapshot != first.Snapshot {
			t.Fatalf("采集失败替换了完整快照: %s", fault)
		}
	}
	run("updated", "success")
	readStorageClasses(t, api, siteStorageClassesPath+cursor+first.Snapshot, http.StatusConflict)
	updated := readStorageClasses(t, api, siteStorageClassesPath, http.StatusOK)
	if len(updated.Classes) != 2 || updated.Classes[1].AllowExpansion || updated.Snapshot == first.Snapshot {
		t.Fatalf("刷新后的存储类快照无效: %+v", updated)
	}
	run("empty", "success")
	empty := readStorageClasses(t, api, siteStorageClassesPath, http.StatusOK)
	if empty.Classes == nil || len(empty.Classes) != 0 || empty.Total != 0 || empty.Snapshot == updated.Snapshot {
		t.Fatalf("空存储类列表未发布为完整快照: %+v", empty)
	}
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readStorageClasses(t, api, siteStorageClassesPath, http.StatusNotFound)
}

func readStorageClasses(t *testing.T, api http.Handler, path string, status int) inventory.ClusterStorageClassesPage {
	t.Helper()
	reply := scheduleResponse(t, api, http.MethodGet, path, summaryViewer, "", "", status)
	for _, private := range []string{storageClassBearer, storageClassPrivate} {
		if strings.Contains(reply.Body.String(), private) {
			t.Fatal("存储类响应包含上游私有字段")
		}
	}
	var page inventory.ClusterStorageClassesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, reply, &page)
	}
	return page
}

func assertStorageClassCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-storage-classes", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"name":"z-retained"`) || strings.Contains(output.String(), `"name":"a-immediate"`) {
		t.Fatalf("CLI 未返回指定的存储类页: %s", &output)
	}
}
