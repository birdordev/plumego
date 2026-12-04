package cloudtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const siteWorkloadPoliciesPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/workload-policies?account=" + localKubeAccount + "&region=" + localKubeSite

func TestAcceptanceKubernetesSiteWorkloadPolicies(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-workload-policies"
	const schedulePath = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	var fixture workloadPoliciesFixture
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, profilePath := saveLocalKubernetesFixture(t, ref, upstream)
	profile.WorkloadPolicyReader = filepath.Join(filepath.Dir(profilePath), "workload-policies.json")
	saveWorkloadProfile(t, profile.WorkloadPolicyReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: workloadPoliciesBearer,
	})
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

	const plan = `{"kind":"kubernetes-workload-policies","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`
	readSiteWorkloadPolicyPage(t, api, siteWorkloadPoliciesPath, http.StatusNotFound)
	scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "unowned-id", 1), http.StatusBadRequest)
	scheduleResponse(t, api, http.MethodPost, strings.Replace(schedulePath, "/dev-kube/", "/tc/", 1), summaryAdmin, "", plan, http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")

	const freshness = projectBudgetRoot + "/governance/inventory-freshness?scope=site&account=dev-kube"
	var report inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, freshness, summaryViewer, "", "", http.StatusOK), &report)
	if len(report.Items) != 1 || report.Items[0].Kind != "kubernetes-workload-policies" || report.Items[0].CompletedAt == nil {
		t.Fatalf("站点报表缺少工作负载策略快照: %+v", report)
	}

	first := readSiteWorkloadPolicyPage(t, api, siteWorkloadPoliciesPath+"&limit=2", http.StatusOK)
	if first.Total != 5 || first.Snapshot == "" || first.NextOffset != 2 {
		t.Fatalf("快照首页不匹配: %+v", first)
	}
	assertAutoscalerSnapshot(t, first.Policies)
	nextPath := siteWorkloadPoliciesPath + "&offset=2&snapshot=" + first.Snapshot
	next := readSiteWorkloadPolicyPage(t, api, nextPath, http.StatusOK)
	if next.Snapshot != first.Snapshot || next.NextOffset != 0 {
		t.Fatalf("工作负载策略翻页不完整: %+v", next)
	}
	assertDisruptionSnapshot(t, next.Policies, 0)
	assertSiteWorkloadPoliciesCLI(t, api, first.Snapshot)
	readSiteWorkloadPolicyPage(t, api, siteWorkloadPoliciesPath+"&offset=2", http.StatusBadRequest)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(siteWorkloadPoliciesPath, "/finance/", "/shared/", 1), summaryAdmin, "", "", http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, fault := range []string{"budget-forbidden", "pagination-drift", "outside-namespace", "invalid-threshold"} {
		run(fault, "failure")
		retained := readSiteWorkloadPolicyPage(t, api, nextPath, http.StatusOK)
		if retained.Snapshot != first.Snapshot {
			t.Fatalf("采集失败替换了完整快照: %s", fault)
		}
		assertDisruptionSnapshot(t, retained.Policies, 0)
	}
	run("updated", "success")
	readSiteWorkloadPolicyPage(t, api, nextPath, http.StatusConflict)
	updated := readSiteWorkloadPolicyPage(t, api, siteWorkloadPoliciesPath, http.StatusOK)
	if len(updated.Policies) != 5 {
		t.Fatalf("刷新后的盘点缺失数据: %+v", updated)
	}
	assertDisruptionSnapshot(t, updated.Policies[2:], 1)
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readSiteWorkloadPolicyPage(t, api, siteWorkloadPoliciesPath, http.StatusNotFound)
}

func readSiteWorkloadPolicyPage(t *testing.T, api http.Handler, path string, status int) inventory.ClusterWorkloadPoliciesPage {
	t.Helper()
	rec := scheduleResponse(t, api, http.MethodGet, path, summaryViewer, "", "", status)
	if strings.Contains(rec.Body.String(), workloadPolicyPrivate) || strings.Contains(rec.Body.String(), workloadPoliciesBearer) {
		t.Fatal("盘点响应泄露凭据、标签选择器、指标或上游内部信息")
	}
	var page inventory.ClusterWorkloadPoliciesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, rec, &page)
	}
	return page
}

func assertAutoscalerSnapshot(t *testing.T, items []provider.ClusterWorkloadPolicy) {
	t.Helper()
	if len(items) != 2 {
		t.Fatalf("HPA 盘点数量不匹配: %+v", items)
	}
	api, custom := items[0], items[1]
	if api.Name != "api-scale" || api.Namespace != "allowed" || !api.Observed || api.Kind != provider.WorkloadPolicyHPA || api.Autoscaler == nil {
		t.Fatalf("HPA 元数据不匹配: %+v", api)
	}
	a := api.Autoscaler
	if a.TargetAPIVersion != "apps/v1" || a.TargetKind != "Deployment" || a.TargetName != "api" ||
		a.MinReplicas != 1 || a.MaxReplicas != 10 || a.CurrentReplicas == nil || *a.CurrentReplicas != 2 || a.DesiredReplicas == nil || *a.DesiredReplicas != 3 {
		t.Fatalf("HPA 配置或计数不匹配: %+v", a)
	}
	if custom.Name != "custom-scale" || custom.Observed || custom.Autoscaler == nil ||
		custom.Autoscaler.TargetAPIVersion != "workers.example/v1beta1" || custom.Autoscaler.MinReplicas != 0 ||
		custom.Autoscaler.CurrentReplicas == nil || *custom.Autoscaler.CurrentReplicas != 0 {
		t.Fatalf("自定义 HPA 目标或未确认的零值不匹配: %+v", custom)
	}
}

func assertDisruptionSnapshot(t *testing.T, items []provider.ClusterWorkloadPolicy, allowed int32) {
	t.Helper()
	if len(items) != 3 || items[0].Disruption == nil || items[1].Disruption == nil || items[2].Disruption == nil {
		t.Fatalf("PDB 盘点不完整: %+v", items)
	}
	all, filtered, none := items[0], items[1], items[2]
	expected := provider.DisruptionStatus{Allowed: allowed, CurrentHealthy: 2 + allowed, DesiredHealthy: 2, ExpectedPods: 4}
	if all.Name != "budget-all" || all.Kind != provider.WorkloadPolicyPDB || !all.Observed ||
		all.Disruption.Selector != provider.DisruptionSelectAll || all.Disruption.MaxUnavailable != "50%" ||
		all.Disruption.UnhealthyEvictionPolicy != "IfHealthyBudget" || all.Disruption.Status == nil || *all.Disruption.Status != expected {
		t.Fatalf("PDB 匹配范围、百分比阈值或预算状态不匹配: %+v", all.Disruption)
	}
	if filtered.Name != "budget-filtered" || filtered.Observed || filtered.Disruption.Status != nil ||
		filtered.Disruption.Selector != provider.DisruptionSelectFiltered || filtered.Disruption.MinAvailable != "1" ||
		filtered.Disruption.UnhealthyEvictionPolicy != "AlwaysAllow" {
		t.Fatalf("PDB 过期状态或筛选范围不匹配: %+v", filtered.Disruption)
	}
	if none.Name != "budget-none" || none.Observed || none.Disruption.Status != nil ||
		none.Disruption.Selector != provider.DisruptionSelectNone || none.Disruption.MinAvailable != "0" {
		t.Fatalf("PDB 缺失选择器或零值阈值不匹配: %+v", none.Disruption)
	}
}

func assertSiteWorkloadPoliciesCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-workload-policies", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "2", "--limit", "1", "--snapshot", snapshot}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"allowed":0`) || strings.Contains(output.String(), `"name":"budget-filtered"`) {
		t.Fatalf("CLI 未读取指定的工作负载策略页: %s", &output)
	}
}
