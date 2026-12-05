package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const liveSiteInventoryFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_SITE_INVENTORY_FIXTURE"

type liveSiteInventoryFixture struct {
	Profile    cloud.KubernetesSiteProfile `json:"profile"`
	GitVersion string                      `json:"git_version"`
}

func TestAcceptanceLiveKubernetesSiteInventory(t *testing.T) {
	fixture := loadLiveSiteInventoryFixture(t, liveSiteInventoryFixtureEnv)
	profile := fixture.Profile
	db, api := setupBillingSummary(t)
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		fmt.Sprintf(`{"id":%q,"provider":"kubernetes-site","credential_ref":%q}`, localKubeAccount, profile.Ref), http.StatusCreated)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, profile.Site, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	probes := []siteInventoryProbeSpec{
		{controller.NodeScheduleKind, 1}, {controller.ClaimScheduleKind, 1}, {controller.ServiceScheduleKind, 1},
		{controller.IngressScheduleKind, 1}, {controller.NamespacePolicyScheduleKind, 2}, {controller.WorkloadPolicyScheduleKind, 2},
	}
	assertLiveSiteInventoryPreflight(t, db, fixture, path, probes)
	assertSiteInventoryPreflightHasNoWrites(t, db)

	scheduleIDs := make([]string, 0, len(probes))
	schedulePath := projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	for _, probe := range probes {
		request := fmt.Sprintf(`{"kind":%q,"region":%q,"target_id":%q,"enabled":true,"interval_seconds":600}`, probe.Kind, profile.Site, profile.IdentityUID)
		schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, schedulePath, summaryAdmin, "", request, http.StatusCreated))
		scheduleIDs = append(scheduleIDs, schedule.ID)
	}
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{profile.Ref: path}, nil))
	t.Cleanup(func() { stop(); wait() })
	for _, id := range scheduleIDs {
		waitSiteScheduleOutcome(t, db, id, "success")
	}

	assertLiveSiteAssetSnapshots(t, api, profile)
	assertLiveSitePolicySnapshots(t, api, profile)
	assertLiveSiteInventoryFreshness(t, api, probes)

	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	target := strings.Replace(liveSiteSnapshotPath(profile, "workload-policies"), "/finance/", "/shared/", 1)
	scheduleResponse(t, api, http.MethodGet, target, summaryAdmin, "", "", http.StatusNotFound)
	t.Logf("已验证 %s 的六类专项盘点及项目快照", fixture.GitVersion)
}

func loadLiveSiteInventoryFixture(t *testing.T, env string) liveSiteInventoryFixture {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		t.Skip("未配置专用的真实 Kubernetes 专项盘点夹具")
	}
	if os.Getenv("CLOUD_MANAGER_TEST_DATABASE_URL") == "" {
		t.Fatal("真实 Kubernetes 专项盘点需要独立的 PostgreSQL 测试库")
	}
	var fixture liveSiteInventoryFixture
	if err := cloud.LoadPrivateProfile(path, &fixture); err != nil {
		t.Fatal(err)
	}
	profile := fixture.Profile
	endpoint, err := url.Parse(profile.Endpoint)
	if err != nil {
		t.Fatal("真实 Kubernetes 测试端点格式无效")
	}
	ip, err := netip.ParseAddr(endpoint.Hostname())
	if err != nil || !ip.IsLoopback() || endpoint.Scheme != "https" || endpoint.User != nil ||
		profile.IdentityNamespace != liveKubernetesAnchor || !slices.Equal(profile.Namespaces, []string{liveKubernetesNamespace}) ||
		profile.CredentialRevision != 2 || !identity.ValidCredentialReference(profile.Ref) || !provider.ValidKubernetesGitVersion(fixture.GitVersion) {
		t.Fatal("真实 Kubernetes 专项盘点需要回环 HTTPS 端点、专用命名空间和当前夹具凭据代次")
	}
	return fixture
}

func assertLiveSiteInventoryPreflight(t *testing.T, db *sql.DB, fixture liveSiteInventoryFixture, path string, probes []siteInventoryProbeSpec) {
	t.Helper()
	profile := fixture.Profile
	remote, _ := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	mapping := filepath.Join(t.TempDir(), "controller-profiles.json")
	saveWorkloadProfile(t, mapping, map[string]string{profile.Ref: path})
	getenv := func(key string) string {
		if key == cloud.ControllerProfilesEnv {
			return mapping
		}
		return ""
	}
	run := func(approved []siteInventoryProbeSpec) (siteInventoryPreflightReport, error) {
		t.Helper()
		input := siteInventoryPreflightManifest(t, "finance", remote, profile.Ref, fixture.GitVersion, profile.Namespaces, 192, approved)
		var output bytes.Buffer
		err := commands.RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), identity.Scope{Tenant: "tenant", Project: "finance"},
			summaryAdmin, getenv, bytes.NewReader(input), &output, nil)
		var report siteInventoryPreflightReport
		if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil {
			t.Fatalf("无法解析真实专项预检报告: %v（%v）", decodeErr, err)
		}
		return report, err
	}
	report, err := run(probes)
	if err != nil || !report.Passed || len(report.Cases) != 1 || len(report.Cases[0].Kubernetes.Probes) != len(probes) {
		t.Fatalf("真实 K3s 专项预检失败: %+v（%v）", report, err)
	}
	for i, actual := range report.Cases[0].Kubernetes.Probes {
		if actual.Kind != probes[i].Kind || actual.Objects == nil || *actual.Objects < probes[i].Minimum || actual.Issue != "" {
			t.Fatalf("专项清单与实时证据不匹配: %+v", actual)
		}
	}

	mismatched := profile
	mismatched.WorkloadPolicyReader = profile.NamespacePolicyReader
	saveWorkloadProfile(t, path, mismatched)
	report, err = run(probes[len(probes)-1:])
	saveWorkloadProfile(t, path, profile)
	if err == nil {
		t.Fatal("真实 K3s 接受了不具备工作负载策略权限的读取身份")
	}
	assertSiteInventoryProbeIssue(t, report, controller.WorkloadPolicyScheduleKind, "unauthorized")
}

func assertLiveSiteInventoryFreshness(t *testing.T, api http.Handler, probes []siteInventoryProbeSpec) {
	t.Helper()
	path := projectBudgetRoot + "/governance/inventory-freshness?scope=site&account=" + localKubeAccount
	var report inventory.FreshnessReport
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, summaryViewer, "", "", http.StatusOK), &report)
	if len(report.Items) != len(probes) {
		t.Fatalf("已发布计划数量与预检清单不一致: %+v", report.Items)
	}
	for _, probe := range probes {
		if !slices.ContainsFunc(report.Items, func(item inventory.FreshnessItem) bool {
			return item.Kind == string(probe.Kind) && item.CompletedAt != nil
		}) {
			t.Fatalf("站点新鲜度缺少已发布的专项 %s", probe.Kind)
		}
	}
}

func liveSiteSnapshotPath(profile cloud.KubernetesSiteProfile, resource string) string {
	path := projectBudgetRoot + "/assets/kubernetes-clusters/" + url.PathEscape(profile.IdentityUID) + "/" + resource
	return path + "?" + url.Values{"account": {localKubeAccount}, "region": {profile.Site}}.Encode()
}

func readLiveSiteSnapshot[T any](t *testing.T, api http.Handler, profile cloud.KubernetesSiteProfile, resource string) T {
	t.Helper()
	result := scheduleResponse(t, api, http.MethodGet, liveSiteSnapshotPath(profile, resource), summaryViewer, "", "", http.StatusOK)
	var data T
	testsupport.DecodeProjectData(t, result, &data)
	return data
}

func assertLiveSiteAssetSnapshots(t *testing.T, api http.Handler, profile cloud.KubernetesSiteProfile) {
	t.Helper()
	nodes := readLiveSiteSnapshot[inventory.ClusterNodesPage](t, api, profile, "nodes")
	if nodes.Snapshot == "" || len(nodes.Nodes) == 0 {
		t.Fatal("真实站点的节点快照为空")
	}
	claims := readLiveSiteSnapshot[inventory.ClusterClaimsPage](t, api, profile, "claims")
	if claims.Snapshot == "" || len(claims.Claims) != 1 || claims.Claims[0].Name != "acceptance-claim" ||
		claims.Claims[0].Phase != "Bound" || claims.Claims[0].Volume == nil || !claims.Claims[0].Volume.NodeBound {
		t.Fatalf("PVC 快照缺少经身份核验的节点绑定卷: %+v", claims.Claims)
	}
	services := readLiveSiteSnapshot[inventory.ClusterServicesPage](t, api, profile, "services")
	if services.Snapshot == "" || len(services.Services) != 1 || services.Services[0].Name != "acceptance-service" ||
		services.Services[0].Endpoints == nil || services.Services[0].Endpoints.Ready < 1 {
		t.Fatalf("Service 快照缺少 EndpointSlice 的就绪地址: %+v", services.Services)
	}
	ingresses := readLiveSiteSnapshot[inventory.ClusterIngressesPage](t, api, profile, "ingresses")
	if ingresses.Snapshot == "" || len(ingresses.Ingresses) != 1 || len(ingresses.Ingresses[0].Routes) != 1 {
		t.Fatalf("Ingress 路由快照不完整: %+v", ingresses.Ingresses)
	}
	backend := ingresses.Ingresses[0].Routes[0].Service
	if backend == nil || backend.Name != "acceptance-service" || backend.PortName != "test" ||
		backend.ServiceUID != services.Services[0].UID || backend.State != provider.IngressReportedReady {
		t.Fatalf("Ingress 未关联真实 Service UID、端口及后端状态: %+v", backend)
	}
}

func assertLiveSitePolicySnapshots(t *testing.T, api http.Handler, profile cloud.KubernetesSiteProfile) {
	t.Helper()
	policies := readLiveSiteSnapshot[inventory.ClusterNamespacePoliciesPage](t, api, profile, "namespace-policies")
	if policies.Snapshot == "" || len(policies.Policies) != 2 || policies.Policies[0].Kind != provider.PolicyKindLimitRange {
		t.Fatalf("命名空间策略快照不完整: %+v", policies.Policies)
	}
	quota := policies.Policies[1].Quota
	if quota == nil || len(quota.Resources) != 1 || quota.Resources[0].Resource != "pods" ||
		quota.Resources[0].Hard != "10" || quota.Resources[0].State != provider.QuotaWithinLimit {
		t.Fatalf("真实配额的生效上限或用量状态不匹配: %+v", quota)
	}
	workloads := readLiveSiteSnapshot[inventory.ClusterWorkloadPoliciesPage](t, api, profile, "workload-policies")
	if workloads.Snapshot == "" || len(workloads.Policies) != 2 {
		t.Fatalf("工作负载策略快照不完整: %+v", workloads.Policies)
	}
	hpa, pdb := workloads.Policies[0], workloads.Policies[1]
	if hpa.Autoscaler == nil || hpa.Autoscaler.TargetName != "acceptance-inventory" || hpa.Autoscaler.MinReplicas != 1 || hpa.Autoscaler.MaxReplicas != 2 {
		t.Fatalf("真实 HPA 投影错误: %+v", hpa)
	}
	if !pdb.Observed || pdb.Disruption == nil || pdb.Disruption.Status == nil || pdb.Disruption.Status.Allowed != 0 {
		t.Fatalf("真实 PDB 当前代次的预算状态错误: %+v", pdb)
	}
}
