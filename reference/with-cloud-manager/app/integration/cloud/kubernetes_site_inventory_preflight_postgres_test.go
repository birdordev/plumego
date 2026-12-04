package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

type siteInventoryProbeSpec struct {
	Kind    provider.Kind `json:"kind"`
	Minimum int           `json:"minimum_objects"`
}

type siteInventoryPreflightReport struct {
	Passed       bool   `json:"passed"`
	BindingIssue string `json:"binding_issue"`
	Cases        []struct {
		Issue      string `json:"issue"`
		Requests   int32  `json:"requests"`
		Kubernetes struct {
			Probes []struct {
				Kind    provider.Kind `json:"kind"`
				Objects *int          `json:"objects"`
				Issue   string        `json:"issue"`
			} `json:"inventory_probes"`
		} `json:"kubernetes"`
	} `json:"cases"`
}

func TestAcceptanceKubernetesSiteInventoryPreflight(t *testing.T) {
	db, api := setupBillingSummary(t)
	fixture := siteInventoryPreflightFixture{db: db}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	const ref = "fixture/dev-kube-inventory-preflight"
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	identityRef := installInventoryPreflightReaders(t, &profile, path)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		fmt.Sprintf(`{"id":%q,"provider":"kubernetes-site","credential_ref":%q}`, localKubeAccount, ref), http.StatusCreated)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", localKubeAccount}, path); err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(t.TempDir(), "profiles.json")
	saveWorkloadProfile(t, mapping, map[string]string{ref: path})
	getenv := func(key string) string {
		if key == cloud.ControllerProfilesEnv {
			return mapping
		}
		return ""
	}

	probes := []siteInventoryProbeSpec{
		{controller.NodeScheduleKind, 1}, {controller.ClaimScheduleKind, 1}, {controller.ServiceScheduleKind, 1},
		{controller.IngressScheduleKind, 1}, {controller.NamespacePolicyScheduleKind, 1}, {controller.WorkloadPolicyScheduleKind, 1},
	}
	run := func(project string, maxRequests int, approved []siteInventoryProbeSpec) siteInventoryPreflightReport {
		t.Helper()
		payload := siteInventoryPreflightManifest(t, project, identityRef, ref, "v1.31.4+k3s1", []string{"allowed"}, maxRequests, approved)
		var output bytes.Buffer
		start := fixture.requests.Load()
		err := commands.RunProjectCloudPreflight(t.Context(), identity.NewAccountAdmin(db), identity.Scope{Tenant: "tenant", Project: project},
			summaryAdmin, getenv, bytes.NewReader(payload), &output, nil)
		var report siteInventoryPreflightReport
		if json.Unmarshal(output.Bytes(), &report) != nil || report.Passed != (err == nil) {
			t.Fatalf("站点预检报告无效: %s (%v)", &output, err)
		}
		if len(report.Cases) == 1 && report.Cases[0].Requests != fixture.requests.Load()-start {
			t.Fatalf("出站调用与预检请求计数不一致: %s", &output)
		}
		for _, private := range []string{identityRef, ref, workloadBearer, nodeBearer, storageBearer, servicesBearer,
			ingressBearer, namespacePoliciesBearer, workloadPoliciesBearer, "fixture-private-label", "fixture-workload-policy-private"} {
			if strings.Contains(output.String(), private) {
				t.Fatal("预检报告暴露了私有配置、凭据或对象详情")
			}
		}
		return report
	}

	result := run("finance", 100, probes)
	if !result.Passed || len(result.Cases) != 1 || len(result.Cases[0].Kubernetes.Probes) != len(probes) {
		t.Fatalf("预检未覆盖所有批准的专项: %+v", result)
	}
	for i, check := range result.Cases[0].Kubernetes.Probes {
		if check.Kind != probes[i].Kind || check.Objects == nil || *check.Objects < probes[i].Minimum || check.Issue != "" {
			t.Fatalf("预检专项证据缺失或乱序: %+v", check)
		}
	}
	assertSiteInventoryPreflightHasNoWrites(t, db)

	execBillingSummary(t, db, `INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','dev-kube','shared')`)
	start := fixture.requests.Load()
	if report := run("shared", 100, probes); report.BindingIssue != "account_binding_unverified" || len(report.Cases) != 0 ||
		fixture.requests.Load() != start {
		t.Fatalf("共享账号预检触达了项目专属读取器: %+v", report)
	}
	assertSiteInventoryOwnerProof(t, api, "finance", true)
	assertSiteInventoryOwnerProof(t, api, "shared", false)

	workloadProbe := probes[len(probes)-1:]
	assertSiteInventoryProbeIssue(t, run("finance", 13, workloadProbe), controller.WorkloadPolicyScheduleKind, "request_budget_exhausted")
	assertSiteInventoryProbeIssue(t, run("finance", 100, []siteInventoryProbeSpec{{controller.WorkloadPolicyScheduleKind, 6}}),
		controller.WorkloadPolicyScheduleKind, "minimum_inventory_objects_not_met")
	fault := "quota-page-drift"
	fixture.namespacePolicies.mode.Store(&fault)
	assertSiteInventoryProbeIssue(t, run("finance", 100, probes), controller.NamespacePolicyScheduleKind, "invalid_response")
	fixture.namespacePolicies.mode.Store(nil)

	withoutReader := profile
	withoutReader.WorkloadPolicyReader = ""
	saveWorkloadProfile(t, path, withoutReader)
	assertSiteInventoryProbeIssue(t, run("finance", 100, workloadProbe), controller.WorkloadPolicyScheduleKind, "unsupported")
	saveWorkloadProfile(t, path, profile)
	writeInventoryPreflightReader(t, profile.WorkloadPolicyReader, identityRef, workloadPoliciesBearer, 1)
	assertSiteInventoryProbeIssue(t, run("finance", 100, workloadProbe), controller.WorkloadPolicyScheduleKind, "unauthorized")
	writeInventoryPreflightReader(t, profile.WorkloadPolicyReader, identityRef, workloadBearer, 2)
	assertSiteInventoryProbeIssue(t, run("finance", 100, workloadProbe), controller.WorkloadPolicyScheduleKind, "unauthorized")
	writeInventoryPreflightReader(t, profile.WorkloadPolicyReader, identityRef, workloadPoliciesBearer, 2)

	denied := "budget-forbidden"
	fixture.workloadPolicies.mode.Store(&denied)
	fixture.rotate.Store(true)
	report := run("finance", 100, probes)
	if report.Passed || report.BindingIssue != "account_binding_changed" || len(report.Cases) != 0 {
		t.Fatalf("预检保留了凭据换代前的专项证据: %+v", report)
	}
	assertSiteInventoryPreflightHasNoWrites(t, db)
}

func siteInventoryPreflightManifest(t *testing.T, project, identityRef, ref, version string, namespaces []string,
	maxRequests int, probes []siteInventoryProbeSpec,
) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"version": 3, "tenant": "tenant", "project": project, "cases": []any{map[string]any{
		"name": "local-verified-readers", "provider": provider.KubernetesSite, "account": localKubeAccount, "credential_ref": ref,
		"region": localKubeSite, "expected_identity": identityRef, "kind": provider.KubernetesCluster,
		"minimum_objects": 1, "max_requests": maxRequests,
		"kubernetes": map[string]any{"git_version": version, "namespaces": namespaces, "workload_probe": "list",
			"minimum_workloads": 1, "inventory_probes": probes},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func assertSiteInventoryOwnerProof(t *testing.T, api http.Handler, project string, owned bool) {
	t.Helper()
	path := strings.Replace(projectBudgetRoot, "/finance", "/"+project, 1) + "/cloud-account-preflight-bindings?account=" + localKubeAccount
	response := scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK)
	var evidence identity.ProjectAccountBindingEvidence
	testsupport.DecodeProjectData(t, response, &evidence)
	if len(evidence.Accounts) != 1 || evidence.Accounts[0].Owned != owned {
		t.Fatalf("账号绑定证明的项目归属错误: %+v", evidence.Accounts)
	}
}

func assertSiteInventoryProbeIssue(t *testing.T, report siteInventoryPreflightReport, kind provider.Kind, issue string) {
	t.Helper()
	if report.Passed || len(report.Cases) != 1 || report.Cases[0].Issue != issue {
		t.Fatalf("预检失败码不匹配: %+v", report)
	}
	probes := report.Cases[0].Kubernetes.Probes
	if len(probes) == 0 || probes[len(probes)-1].Kind != kind || probes[len(probes)-1].Issue != issue {
		t.Fatalf("专项预检失败位置不匹配: %+v", probes)
	}
}

func assertSiteInventoryPreflightHasNoWrites(t *testing.T, db *sql.DB) {
	t.Helper()
	var count int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_inventory_schedules WHERE tenant_id='tenant' AND account_id='dev-kube'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("站点预检创建了盘点计划: %d (%v)", count, err)
	}
	for _, table := range []string{"cmp_cluster_nodes", "cmp_cluster_claims", "cmp_cluster_services", "cmp_cluster_ingresses",
		"cmp_cluster_namespace_policies", "cmp_cluster_workload_policies"} {
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("站点预检发布了 %s 快照: %d (%v)", table, count, err)
		}
	}
}

func installInventoryPreflightReaders(t *testing.T, profile *cloud.KubernetesSiteProfile, path string) string {
	t.Helper()
	ref, valid := provider.KubernetesSiteIdentity(profile.Site, profile.IdentityUID)
	if !valid {
		t.Fatal("站点测试身份无效")
	}
	tokenPath := filepath.Join(filepath.Dir(path), "base.token")
	if err := os.WriteFile(tokenPath, []byte(profile.Token), 0600); err != nil {
		t.Fatal(err)
	}
	profile.TokenFile, profile.Token = tokenPath, ""
	for _, reader := range []struct {
		name, token string
		path        *string
	}{
		{"nodes", nodeBearer, &profile.NodeReader}, {"storage", storageBearer, &profile.StorageReader},
		{"services", servicesBearer, &profile.ServiceReader}, {"ingresses", ingressBearer, &profile.IngressReader},
		{"namespace-policies", namespacePoliciesBearer, &profile.NamespacePolicyReader},
		{"workload-policies", workloadPoliciesBearer, &profile.WorkloadPolicyReader},
	} {
		*reader.path = filepath.Join(filepath.Dir(path), reader.name+".json")
		writeInventoryPreflightReader(t, *reader.path, ref, reader.token, profile.CredentialRevision)
	}
	saveWorkloadProfile(t, path, profile)
	return ref
}

func writeInventoryPreflightReader(t *testing.T, path, ref, bearer string, revision int64) {
	t.Helper()
	saveWorkloadProfile(t, path, cloud.SiteNodeProfile{CloudIdentity: ref, CredentialRevision: revision, Token: bearer})
}

type siteInventoryPreflightFixture struct {
	db                *sql.DB
	requests          atomic.Int32
	rotate            atomic.Bool
	nodes             siteNodeFixture
	claims            siteClaimsFixture
	services          siteServicesFixture
	ingresses         siteIngressFixture
	namespacePolicies namespacePoliciesFixture
	workloadPolicies  workloadPoliciesFixture
}

func (f *siteInventoryPreflightFixture) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.requests.Add(1)
	switch r.Header.Get("Authorization") {
	case "Bearer " + storageBearer:
		f.claims.serve(t, w, r)
	case "Bearer " + servicesBearer:
		f.services.serve(t, w, r)
	case "Bearer " + ingressBearer:
		f.ingresses.serve(t, w, r)
	case "Bearer " + namespacePoliciesBearer:
		f.namespacePolicies.serve(t, w, r)
	case "Bearer " + workloadPoliciesBearer:
		if strings.HasSuffix(r.URL.Path, "/poddisruptionbudgets") && f.rotate.Swap(false) {
			if err := rotateSitePreflightBinding(r.Context(), f.db); err != nil {
				t.Error(err)
			}
		}
		f.workloadPolicies.serve(t, w, r)
	default:
		f.nodes.serve(t, w, r)
	}
}

func rotateSitePreflightBinding(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE tenant_id='tenant' AND account_id='dev-kube'`)
	return err
}
