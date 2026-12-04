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
	"with-cloud-manager/internal/provider"
)

const siteServicesPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/services?account=" + localKubeAccount + "&region=" + localKubeSite
const servicesBearer = "fixture-service-inventory-reader"

func TestAcceptanceKubernetesSiteServices(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-services"
	const schedulePath = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	var fixture siteServicesFixture
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, profilePath := saveLocalKubernetesFixture(t, ref, server)
	profile.ServiceReader = filepath.Join(filepath.Dir(profilePath), "services.json")
	saveWorkloadProfile(t, profile.ServiceReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: servicesBearer,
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
	const plan = `{"kind":"kubernetes-services","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`
	scheduleResponse(t, api, http.MethodPost, strings.Replace(schedulePath, "/dev-kube/", "/tc/", 1), summaryAdmin, "", plan, http.StatusBadRequest)
	scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-cluster", 1), http.StatusBadRequest)
	readSiteServicesPage(t, api, siteServicesPath, summaryViewer, http.StatusNotFound)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	const freshness = projectBudgetRoot + "/governance/inventory-freshness?scope=site&account=dev-kube"
	var report inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, freshness, summaryViewer, "", "", http.StatusOK), &report)
	if len(report.Items) != 1 || report.Items[0].Kind != "kubernetes-services" || report.Items[0].CompletedAt == nil {
		t.Fatalf("计划未出现在站点报表中: %+v", report)
	}

	first := readSiteServicesPage(t, api, siteServicesPath+"&limit=1", summaryViewer, http.StatusOK)
	if len(first.Services) != 1 || first.Services[0].Name != "dns-alias" || first.Services[0].Type != "ExternalName" ||
		first.Services[0].Endpoints != nil || first.Total != 2 || first.NextOffset != 1 || first.Snapshot == "" {
		t.Fatalf("外部名称 Service 或快照首页不匹配: %+v", first)
	}
	nextPath := siteServicesPath + "&offset=1&snapshot=" + first.Snapshot
	final := readSiteServicesPage(t, api, nextPath, summaryViewer, http.StatusOK)
	if len(final.Services) != 1 || final.Snapshot != first.Snapshot || final.NextOffset != 0 {
		t.Fatalf("Service 翻页不完整: %+v", final)
	}
	assertServiceBackendCount(t, final.Services[0], 1)
	assertSiteServicesCLI(t, api, first.Snapshot)
	readSiteServicesPage(t, api, siteServicesPath+"&offset=1", summaryViewer, http.StatusBadRequest)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	readSiteServicesPage(t, api, strings.Replace(siteServicesPath, "/finance/", "/shared/", 1), summaryAdmin, http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, mode := range []string{"endpoint-forbidden", "endpoint-page-drift", "endpoint-other-namespace", "endpoint-bad-address"} {
		run(mode, "failure")
		retained := readSiteServicesPage(t, api, nextPath, summaryViewer, http.StatusOK)
		if retained.Snapshot != first.Snapshot || len(retained.Services) != 1 {
			t.Fatalf("采集失败替换了完整快照: %s", mode)
		}
		assertServiceBackendCount(t, retained.Services[0], 1)
	}
	run("healthy", "success")
	readSiteServicesPage(t, api, nextPath, summaryViewer, http.StatusConflict)
	updated := readSiteServicesPage(t, api, siteServicesPath, summaryViewer, http.StatusOK)
	if len(updated.Services) != 2 {
		t.Fatal("重新盘点后的服务快照不完整")
	}
	assertServiceBackendCount(t, updated.Services[1], 2)
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readSiteServicesPage(t, api, siteServicesPath, summaryViewer, http.StatusNotFound)
}

func assertServiceBackendCount(t *testing.T, item provider.ClusterService, ready int) {
	t.Helper()
	expected := provider.ServiceEndpoints{Slices: 2, UnverifiedSlices: 2, Addresses: 4, Ready: ready, Terminating: 1}
	if item.Name != "web" || item.Type != "NodePort" || item.ExternalIPs != 1 || item.LoadBalancerIngress != 0 || !item.PublishNotReadyAddresses || item.Headless ||
		len(item.Ports) != 1 || item.Ports[0] != (provider.ServicePort{Name: "https", Protocol: "TCP", Port: 443, NodePort: 30443}) ||
		item.Endpoints == nil || *item.Endpoints != expected {
		t.Fatalf("服务暴露或后端汇总不匹配: %+v，端点: %+v", item, item.Endpoints)
	}
}

func readSiteServicesPage(t *testing.T, api http.Handler, path, token string, status int) inventory.ClusterServicesPage {
	t.Helper()
	result := scheduleResponse(t, api, http.MethodGet, path, token, "", "", status)
	for _, private := range []string{servicesBearer, "10.42.0.", "private.example.test", "192.0.2.17", "old-owner-uid", "private-selector"} {
		if strings.Contains(result.Body.String(), private) {
			t.Fatal("服务快照暴露了上游地址、选择器或管理信息")
		}
	}
	var data inventory.ClusterServicesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, result, &data)
	}
	return data
}

func assertSiteServicesCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-services", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"ready":1`) || strings.Contains(output.String(), `"name":"dns-alias"`) {
		t.Fatalf("CLI 未读取指定的服务快照页: %v %s", err, &output)
	}
}

type siteServicesFixture struct {
	mode atomic.Pointer[string]
}

func (f *siteServicesFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+servicesBearer {
		fixture := siteNodeFixture{}
		fixture.serve(t, w, r)
		return
	}
	if r.Method != http.MethodGet {
		t.Error("服务盘点发出了非只读请求")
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
	case "/api/v1/namespaces/allowed/services":
		writeSiteServicesFixturePage(t, w, r)
	case "/apis/discovery.k8s.io/v1/namespaces/allowed/endpointslices":
		writeSiteEndpointFixturePage(t, w, r, mode)
	default:
		t.Error("服务盘点访问了未授权资源或命名空间")
		w.WriteHeader(http.StatusNotFound)
	}
}

func writeSiteServicesFixturePage(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	name, uid, next := "web", "web-uid", "service+next"
	spec := map[string]any{"type": "NodePort", "publishNotReadyAddresses": true, "clusterIP": "10.42.0.22",
		"selector": map[string]string{"app": "private-selector"}, "externalIPs": []string{"192.0.2.17"},
		"ports": []any{map[string]any{"name": "https", "port": 443, "nodePort": 30443}}}
	switch r.URL.Query().Get("continue") {
	case "":
	case "service+next":
		name, uid, next = "dns-alias", "alias-uid", ""
		spec = map[string]any{"type": "ExternalName", "externalName": "private.example.test"}
	default:
		t.Error("Service 的原始分页游标没有保留")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "v1", "kind": "ServiceList",
		"metadata": map[string]string{"resourceVersion": "60", "continue": next}, "items": []any{map[string]any{
			"metadata": map[string]string{"name": name, "uid": uid, "namespace": "allowed", "resourceVersion": "59"},
			"spec":     spec,
		}}})
}

func writeSiteEndpointFixturePage(t *testing.T, w http.ResponseWriter, r *http.Request, mode string) {
	t.Helper()
	if mode == "endpoint-forbidden" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	version, next := "70", "slice+next"
	var items []any
	switch r.URL.Query().Get("continue") {
	case "":
		items = append(items, siteEndpointSlice("web-first", "allowed", "web-uid", []any{
			siteEndpoint("10.42.0.2", true, false), siteEndpoint("10.42.0.3", nil, false), siteEndpoint("10.42.0.4", true, true),
		}))
	case "slice+next":
		next = ""
		ns, address := "allowed", "10.42.0.5"
		switch mode {
		case "endpoint-page-drift":
			version = "71"
		case "endpoint-other-namespace":
			ns = "outside"
		case "endpoint-bad-address":
			address = "fd00::9"
		}
		items = append(items, siteEndpointSlice("web-second", ns, "web-uid", []any{
			siteEndpoint("10.42.0.2", mode == "healthy", false), siteEndpoint(address, false, false),
		}), siteEndpointSlice("old-web", "allowed", "old-owner-uid", []any{siteEndpoint("10.42.0.9", true, false)}),
			siteEndpointSlice("label-only", "allowed", "", []any{siteEndpoint("10.42.0.10", true, false)}))
	default:
		t.Error("EndpointSlice 的原始分页游标没有保留")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	writeWorkloadFixture(t, w, map[string]any{"apiVersion": "discovery.k8s.io/v1", "kind": "EndpointSliceList",
		"metadata": map[string]string{"resourceVersion": version, "continue": next}, "items": items})
}

func siteEndpointSlice(name, namespace, serviceUID string, endpoints []any) map[string]any {
	metadata := map[string]any{"name": name, "uid": "uid-" + name, "namespace": namespace, "resourceVersion": "69",
		"labels": map[string]string{"kubernetes.io/service-name": "web"}}
	if serviceUID != "" {
		metadata["ownerReferences"] = []any{map[string]string{"kind": "Service", "apiVersion": "v1", "name": "web", "uid": serviceUID}}
	}
	return map[string]any{"metadata": metadata, "addressType": "IPv4", "endpoints": endpoints}
}

func siteEndpoint(address string, ready any, terminating bool) map[string]any {
	return map[string]any{"addresses": []string{address}, "conditions": map[string]any{"ready": ready, "terminating": terminating}}
}
