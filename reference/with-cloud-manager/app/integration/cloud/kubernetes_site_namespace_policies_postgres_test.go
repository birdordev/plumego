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

const namespacePoliciesPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/namespace-policies?account=" + localKubeAccount + "&region=" + localKubeSite

func TestAcceptanceKubernetesSiteNamespacePolicies(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-namespace-policies"
	const schedulePath = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	var fixture namespacePoliciesFixture
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, profilePath := saveLocalKubernetesFixture(t, ref, server)
	profile.NamespacePolicyReader = filepath.Join(filepath.Dir(profilePath), "namespace-policies.json")
	saveWorkloadProfile(t, profile.NamespacePolicyReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: namespacePoliciesBearer,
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

	const plan = `{"kind":"kubernetes-namespace-policies","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`
	scheduleResponse(t, api, http.MethodPost, strings.Replace(schedulePath, "/dev-kube/", "/tc/", 1), summaryAdmin, "", plan, http.StatusBadRequest)
	scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-cluster", 1), http.StatusBadRequest)
	readNamespacePoliciesPage(t, api, namespacePoliciesPath, http.StatusNotFound)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")

	const freshness = projectBudgetRoot + "/governance/inventory-freshness?scope=site&account=dev-kube"
	var report inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, freshness, summaryViewer, "", "", http.StatusOK), &report)
	if len(report.Items) != 1 || report.Items[0].Kind != "kubernetes-namespace-policies" || report.Items[0].CompletedAt == nil {
		t.Fatalf("站点报表未记录配额快照: %+v", report)
	}

	first := readNamespacePoliciesPage(t, api, namespacePoliciesPath+"&limit=1", http.StatusOK)
	if len(first.Policies) != 1 || first.Total != 3 || first.NextOffset != 1 || first.Snapshot == "" {
		t.Fatalf("快照首页不完整: %+v", first)
	}
	assertNamespaceLimitRange(t, first.Policies[0])
	nextPath := namespacePoliciesPath + "&offset=1&snapshot=" + first.Snapshot
	next := readNamespacePoliciesPage(t, api, nextPath, http.StatusOK)
	assertNamespaceQuotas(t, next, first.Snapshot, provider.QuotaAtLimit)
	assertNamespacePoliciesCLI(t, api, first.Snapshot)
	readNamespacePoliciesPage(t, api, namespacePoliciesPath+"&offset=1", http.StatusBadRequest)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(namespacePoliciesPath, "/finance/", "/shared/", 1), summaryAdmin, "", "", http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, fault := range []string{"limit-forbidden", "quota-page-drift", "other-namespace", "invalid-quantity"} {
		run(fault, "failure")
		assertNamespaceQuotas(t, readNamespacePoliciesPage(t, api, nextPath, http.StatusOK), first.Snapshot, provider.QuotaAtLimit)
	}
	run("updated", "success")
	readNamespacePoliciesPage(t, api, nextPath, http.StatusConflict)
	updated := readNamespacePoliciesPage(t, api, namespacePoliciesPath+"&limit=1", http.StatusOK)
	assertNamespaceQuotas(t, readNamespacePoliciesPage(t, api, namespacePoliciesPath+"&offset=1&snapshot="+updated.Snapshot, http.StatusOK),
		updated.Snapshot, provider.QuotaWithinLimit)
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readNamespacePoliciesPage(t, api, namespacePoliciesPath, http.StatusNotFound)
}

func readNamespacePoliciesPage(t *testing.T, api http.Handler, path string, status int) inventory.ClusterNamespacePoliciesPage {
	t.Helper()
	result := scheduleResponse(t, api, http.MethodGet, path, summaryViewer, "", "", status)
	for _, private := range []string{namespacePoliciesBearer, "private-namespace-policy"} {
		if strings.Contains(result.Body.String(), private) {
			t.Fatal("策略快照暴露了凭据或非公开元数据")
		}
	}
	var page inventory.ClusterNamespacePoliciesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, result, &page)
	}
	return page
}

func assertNamespaceQuotas(t *testing.T, page inventory.ClusterNamespacePoliciesPage, snapshot, cpuState string) {
	t.Helper()
	if page.Snapshot != snapshot || len(page.Policies) != 2 || page.NextOffset != 0 {
		t.Fatalf("配额快照翻页不完整: %+v", page)
	}
	budget, pending := page.Policies[0], page.Policies[1]
	if budget.Kind != provider.PolicyKindResourceQuota || budget.Name != "budget" || budget.Namespace != "allowed" || budget.Quota == nil {
		t.Fatalf("配额对象不完整: %+v", budget)
	}
	want := map[string]string{"requests.cpu": cpuState, "requests.memory": provider.QuotaOverLimit, "pods": provider.QuotaPendingLimit, "count/services": provider.QuotaUnknownUsage}
	for _, resource := range budget.Quota.Resources {
		if resource.State != want[resource.Resource] {
			t.Fatalf("配额状态不匹配: %+v", resource)
		}
		delete(want, resource.Resource)
	}
	if len(want) != 0 || len(budget.Quota.Scopes) != 1 || budget.Quota.Scopes[0] != "NotTerminating" || len(budget.Quota.ScopeSelector) != 1 {
		t.Fatalf("配额资源或作用范围不完整: %+v", budget.Quota)
	}
	scope := budget.Quota.ScopeSelector[0]
	if scope.Scope != "PriorityClass" || scope.Operator != "In" || len(scope.Values) != 1 || scope.Values[0] != "interactive" {
		t.Fatalf("配额作用范围不匹配: %+v", scope)
	}
	if pending.Name != "pending" || pending.Quota == nil || len(pending.Quota.Resources) != 1 ||
		pending.Quota.Resources[0] != (provider.NamespaceQuotaUsage{Resource: "pods", Configured: "1", State: provider.QuotaPendingLimit}) {
		t.Fatalf("还未上报生效上限的配额不匹配: %+v", pending)
	}
}

func assertNamespaceLimitRange(t *testing.T, item provider.ClusterNamespacePolicy) {
	t.Helper()
	want := provider.NamespaceResourceLimit{Resource: "cpu", Min: "100m", Max: "2", Default: "1", DefaultRequest: "250m", MaxLimitRequestRatio: "4"}
	if item.Name != "container-defaults" || item.Kind != provider.PolicyKindLimitRange || item.Namespace != "allowed" ||
		len(item.LimitRange) != 1 || item.LimitRange[0].Type != "Container" ||
		len(item.LimitRange[0].Resources) != 1 || item.LimitRange[0].Resources[0] != want {
		t.Fatalf("资源限额投影不完整: %+v", item)
	}
}

func assertNamespacePoliciesCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-namespace-policies", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--limit", "1", "--offset", "1", "--snapshot", snapshot}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"state":"at_limit"`) || strings.Contains(output.String(), `"name":"container-defaults"`) {
		t.Fatalf("CLI 配额快照分页内容不匹配: %s", &output)
	}
}
