package cloudtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const siteNetworkPoliciesPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/network-policies?account=" + localKubeAccount + "&region=" + localKubeSite

func TestAcceptanceKubernetesSiteNetworkPolicies(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-network-policies"
	var fixture networkPolicyFixture
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	profile, path := saveLocalKubernetesFixture(t, ref, upstream)
	profile.NetworkPolicyReader = filepath.Join(filepath.Dir(path), "network-policy-reader.json")
	saveWorkloadProfile(t, profile.NetworkPolicyReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: networkPolicyBearer,
	})
	saveWorkloadProfile(t, path, profile)
	const schedules = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"dev-kube","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	const plan = `{"kind":"kubernetes-network-policies","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`
	readNetworkPolicies(t, api, siteNetworkPoliciesPath, http.StatusNotFound)
	scheduleResponse(t, api, http.MethodPost, schedules, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-anchor", 1), http.StatusBadRequest)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedules, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	first := readNetworkPolicies(t, api, siteNetworkPoliciesPath+"&limit=1", http.StatusOK)
	if first.Total != 2 || first.NextOffset != 1 || len(first.Policies) != 1 {
		t.Fatalf("网络策略首页错误: %+v", first)
	}
	isolation := first.Policies[0]
	if isolation.Name != "a-default-isolation" || isolation.PodSelector != "all" || isolation.Ingress == nil || isolation.Egress == nil ||
		len(isolation.Ingress.Rules) != 0 || len(isolation.Egress.Rules) != 0 {
		t.Fatalf("空隔离方向的语义错误: %+v", isolation)
	}
	const cursor = "&offset=1&snapshot="
	second := readNetworkPolicies(t, api, siteNetworkPoliciesPath+cursor+first.Snapshot, http.StatusOK)
	if len(second.Policies) != 1 || second.NextOffset != 0 {
		t.Fatalf("网络策略第二页错误: %+v", second)
	}
	assertSelectiveNetworkPolicy(t, second.Policies[0], false)
	readNetworkPolicies(t, api, siteNetworkPoliciesPath+"&offset=1", http.StatusBadRequest)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	scheduleResponse(t, api, http.MethodGet, strings.Replace(siteNetworkPoliciesPath, "/finance/", "/shared/", 1), summaryAdmin, "", "", http.StatusNotFound)
	assertNetworkPolicyCLI(t, api, first.Snapshot)
	assertLiveSiteInventoryFreshness(t, api, []siteInventoryProbeSpec{{"kubernetes-network-policies", 2}})

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, fault := range []string{"forbidden", "outside", "revision-drift", "duplicate", "invalid-port"} {
		run(fault, "failure")
		if got := readNetworkPolicies(t, api, siteNetworkPoliciesPath+cursor+first.Snapshot, http.StatusOK); got.Snapshot != first.Snapshot {
			t.Fatalf("采集失败替换了完整快照: %s", fault)
		}
	}
	run("updated", "success")
	readNetworkPolicies(t, api, siteNetworkPoliciesPath+cursor+first.Snapshot, http.StatusConflict)
	updated := readNetworkPolicies(t, api, siteNetworkPoliciesPath, http.StatusOK)
	if len(updated.Policies) != 2 || updated.Snapshot == first.Snapshot {
		t.Fatalf("刷新后的网络策略快照无效: %+v", updated)
	}
	assertSelectiveNetworkPolicy(t, updated.Policies[1], true)
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readNetworkPolicies(t, api, siteNetworkPoliciesPath, http.StatusNotFound)
}

func readNetworkPolicies(t *testing.T, api http.Handler, path string, status int) inventory.ClusterNetworkPoliciesPage {
	t.Helper()
	reply := scheduleResponse(t, api, http.MethodGet, path, summaryViewer, "", "", status)
	for _, private := range []string{networkPolicyBearer, networkPolicyPrivate, "2001:db8:90:"} {
		if strings.Contains(reply.Body.String(), private) {
			t.Fatal("网络策略响应包含上游私有字段")
		}
	}
	var page inventory.ClusterNetworkPoliciesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, reply, &page)
	}
	return page
}

func assertSelectiveNetworkPolicy(t *testing.T, policy provider.ClusterNetworkPolicy, withEgress bool) {
	t.Helper()
	if policy.Name != "z-selective-ingress" || policy.PodSelector != "filtered" || policy.Ingress == nil ||
		len(policy.Ingress.Rules) != 1 || (policy.Egress != nil) != withEgress {
		t.Fatalf("策略声明语义不匹配: %+v", policy)
	}
	rule := policy.Ingress.Rules[0]
	if !slices.Equal(rule.Ports, []provider.NetworkPolicyPort{
		{Protocol: "TCP", Number: 8040, End: 8045}, {Protocol: "UDP", Name: "metrics"}, {Protocol: "SCTP"},
	}) || !slices.Equal(rule.Peers, []provider.NetworkPolicyPeer{
		{NamespaceSelector: "all", PodSelector: "filtered"}, {AddressFamily: "IPv6", ExcludedCIDRs: 1},
	}) {
		t.Fatalf("网络策略端口或对端投影错误: %+v", rule)
	}
	if withEgress && (len(policy.Egress.Rules) != 1 || len(policy.Egress.Rules[0].Ports) != 0 || len(policy.Egress.Rules[0].Peers) != 0) {
		t.Fatalf("不限制端口及对端的规则未被保留: %+v", policy.Egress)
	}
}

func assertNetworkPolicyCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-network-policies", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), `"name":"z-selective-ingress"`) || strings.Contains(output.String(), `"name":"a-default-isolation"`) {
		t.Fatalf("CLI 未返回指定的网络策略页: %s", &output)
	}
}
