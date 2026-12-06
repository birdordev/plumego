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

const siteIngressesPath = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/ingresses?account=" + localKubeAccount + "&region=" + localKubeSite
const ingressBearer = "fixture-ingress-inventory-reader"

func TestAcceptanceKubernetesSiteIngresses(t *testing.T) {
	db, api := setupBillingSummary(t)
	const ref = "fixture/dev-kube-ingresses"
	const schedulePath = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	var fixture siteIngressFixture
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	profile, profilePath := saveLocalKubernetesFixture(t, ref, server)
	profile.ObserveIngressClasses = true
	profile.IngressReader = filepath.Join(filepath.Dir(profilePath), "ingresses.json")
	saveWorkloadProfile(t, profile.IngressReader, cloud.SiteNodeProfile{
		CloudIdentity: "kubernetes-site:anchor-uid:dev-local", CredentialRevision: 2, Token: ingressBearer,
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
	const plan = `{"kind":"kubernetes-ingresses","region":"dev-local","target_id":"anchor-uid","enabled":true,"interval_seconds":600}`
	scheduleResponse(t, api, http.MethodPost, strings.Replace(schedulePath, "/dev-kube/", "/tc/", 1), summaryAdmin, "", plan, http.StatusBadRequest)
	scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", strings.Replace(plan, "anchor-uid", "wrong-cluster", 1), http.StatusBadRequest)
	readSiteIngressPage(t, api, siteIngressesPath, summaryViewer, http.StatusNotFound)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", plan, http.StatusCreated))
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	t.Cleanup(func() { stop(); wait() })
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	const freshness = projectBudgetRoot + "/governance/inventory-freshness?scope=site&account=dev-kube"
	var report inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, freshness, summaryViewer, "", "", http.StatusOK), &report)
	if len(report.Items) != 1 || report.Items[0].Kind != "kubernetes-ingresses" || report.Items[0].CompletedAt == nil {
		t.Fatalf("入口计划未出现在站点报表中: %+v", report)
	}

	first := readSiteIngressPage(t, api, siteIngressesPath+"&limit=1", summaryViewer, http.StatusOK)
	if len(first.Ingresses) != 1 || first.Ingresses[0].Name != "placeholder" || len(first.Ingresses[0].Routes) != 0 ||
		first.Total != 2 || first.NextOffset != 1 || first.Snapshot == "" {
		t.Fatalf("入口快照首页不匹配: %+v", first)
	}
	nextPath := siteIngressesPath + "&offset=1&snapshot=" + first.Snapshot
	final := readSiteIngressPage(t, api, nextPath, summaryViewer, http.StatusOK)
	if len(final.Ingresses) != 1 || final.Snapshot != first.Snapshot || final.NextOffset != 0 {
		t.Fatalf("入口快照翻页不完整: %+v", final)
	}
	assertIngressBackends(t, final.Ingresses[0], provider.IngressEndpointsUnverified)
	for _, item := range []provider.ClusterIngress{first.Ingresses[0], final.Ingresses[0]} {
		class := item.ClassObservation
		if class == nil || class.State != provider.IngressClassResolved || class.UID != "class-uid" ||
			class.Controller != "traefik.io/ingress-controller" || class.Default == nil || !*class.Default || class.ParametersScope != "Namespace" {
			t.Fatalf("快照没有核验入口类: %+v", class)
		}
	}
	if fixture.classReads.Load() != 1 {
		t.Fatal("同一类被重复读取")
	}
	assertSiteIngressCLI(t, api, first.Snapshot)
	readSiteIngressPage(t, api, siteIngressesPath+"&offset=1", summaryViewer, http.StatusBadRequest)
	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	readSiteIngressPage(t, api, strings.Replace(siteIngressesPath, "/finance/", "/shared/", 1), summaryAdmin, http.StatusNotFound)

	run := func(mode, outcome string) {
		t.Helper()
		fixture.mode.Store(&mode)
		execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp(),last_outcome=NULL WHERE schedule_id=$1::bigint`, schedule.ID)
		waitSiteScheduleOutcome(t, db, schedule.ID, outcome)
	}
	for _, mode := range []string{"endpoint-forbidden", "ingress-page-drift", "ingress-other-namespace", "class-forbidden", "class-wrong-name"} {
		run(mode, "failure")
		retained := readSiteIngressPage(t, api, nextPath, summaryViewer, http.StatusOK)
		if retained.Snapshot != first.Snapshot || len(retained.Ingresses) != 1 {
			t.Fatalf("读取失败后替换了完整快照: %s", mode)
		}
		assertIngressBackends(t, retained.Ingresses[0], provider.IngressEndpointsUnverified)
	}
	run("class-absent", "success")
	missing := readSiteIngressPage(t, api, siteIngressesPath, summaryViewer, http.StatusOK)
	for _, item := range missing.Ingresses {
		if class := item.ClassObservation; class == nil || class.State != provider.IngressClassMissing || class.Default != nil || class.UID != "" {
			t.Fatalf("未准确记录缺失的入口类: %+v", class)
		}
	}
	run("healthy-admin", "success")
	readSiteIngressPage(t, api, nextPath, summaryViewer, http.StatusConflict)
	updated := readSiteIngressPage(t, api, siteIngressesPath, summaryViewer, http.StatusOK)
	if len(updated.Ingresses) != 2 {
		t.Fatal("重新盘点后的快照不完整")
	}
	assertIngressBackends(t, updated.Ingresses[1], provider.IngressReportedReady)
	previousReads := fixture.classReads.Load()
	profile.ObserveIngressClasses = false
	saveWorkloadProfile(t, profilePath, profile)
	run("healthy-admin", "success")
	withoutClassReads := readSiteIngressPage(t, api, siteIngressesPath, summaryViewer, http.StatusOK)
	if len(withoutClassReads.Ingresses) != 2 || withoutClassReads.Ingresses[1].ClassName != "traefik" ||
		withoutClassReads.Ingresses[1].ClassObservation != nil || fixture.classReads.Load() != previousReads {
		t.Fatal("关闭入口类核验后，原有入口盘点发生变化")
	}
	execBillingSummary(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=3 WHERE (tenant_id,account_id)=('tenant','dev-kube')`)
	readSiteIngressPage(t, api, siteIngressesPath, summaryViewer, http.StatusNotFound)
}

func assertIngressBackends(t *testing.T, item provider.ClusterIngress, adminState string) {
	t.Helper()
	if item.Name != "web-routes" || item.ClassName != "traefik" || !item.TLSConfigured || item.LoadBalancerAddresses != 1 ||
		len(item.TLSHosts) != 1 || item.TLSHosts[0] != "apps.example.test" || len(item.Routes) != 6 {
		t.Fatalf("入口元数据、TLS 或路由汇总不匹配: %+v", item)
	}
	httpRoute, admin := item.Routes[0], item.Routes[1]
	if !httpRoute.DefaultBackend || httpRoute.Service == nil || httpRoute.Service.PortName != "http" ||
		httpRoute.Service.State != provider.IngressReportedReady || httpRoute.Service.Endpoints == nil ||
		httpRoute.Service.Endpoints.Ready != 1 || httpRoute.Service.Endpoints.Addresses != 1 || httpRoute.Service.Endpoints.UnverifiedSlices != 0 {
		t.Fatalf("默认后端没有按命名端口绑定: %+v", httpRoute.Service)
	}
	if admin.DefaultBackend || admin.Host != "apps.example.test" || admin.Path != "/admin" || admin.PathType != "Prefix" ||
		admin.Service == nil || admin.Service.Port != 8443 || admin.Service.ServiceUID != "web-uid" ||
		admin.Service.State != adminState || admin.Service.Endpoints == nil || admin.Service.Endpoints.UnverifiedSlices != 1 ||
		admin.Service.Endpoints.Addresses != 1 {
		t.Fatalf("具名端口和数值端口的后端被混淆: %+v", admin.Service)
	}
	for offset, expected := range []string{provider.IngressServiceMissing, provider.IngressServicePortMissing, provider.IngressExternalName} {
		backend := item.Routes[offset+2].Service
		if backend == nil || backend.State != expected || backend.Endpoints != nil {
			t.Fatalf("缺失或外部引用的分类不正确: %+v", backend)
		}
	}
	if resource := item.Routes[5].Resource; resource == nil || resource.APIGroup != "example.test" || resource.Kind != "StorageBucket" {
		t.Fatal("同命名空间的资源引用未保留")
	}
}

func readSiteIngressPage(t *testing.T, api http.Handler, path, token string, status int) inventory.ClusterIngressesPage {
	t.Helper()
	result := scheduleResponse(t, api, http.MethodGet, path, token, "", "", status)
	for _, private := range []string{ingressBearer, "private-tls-key", "private-annotation", "192.0.2.57", "10.42.0.", "old-web-uid", "private.example.test",
		"private-parameters-namespace", "private-class-config"} {
		if strings.Contains(result.Body.String(), private) {
			t.Fatal("入口快照暴露了 TLS Secret 名称、实际地址或私有限定信息")
		}
	}
	var data inventory.ClusterIngressesPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, result, &data)
	}
	return data
}

func assertSiteIngressCLI(t *testing.T, api http.Handler, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"cluster-ingresses", "tenant", "finance", "anchor-uid", "--account", localKubeAccount, "--region", localKubeSite,
		"--offset", "1", "--limit", "1", "--snapshot", snapshot}
	err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryViewer, &output, server.Client().Transport)
	if err != nil || !strings.Contains(output.String(), `"state":"endpoints_unverified"`) || !strings.Contains(output.String(), `"controller":"traefik.io/ingress-controller"`) ||
		strings.Contains(output.String(), `"name":"placeholder"`) {
		t.Fatalf("CLI 未读取指定的入口快照页: %v %s", err, &output)
	}
}
