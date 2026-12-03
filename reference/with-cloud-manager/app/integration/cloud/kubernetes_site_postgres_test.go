package cloudtest

import (
	"context"
	"database/sql"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

const localKubeAccount = "dev-kube"
const localKubeSite = "dev-local"
const localKubeInventory = projectBudgetRoot + "/assets?kind=kubernetes-cluster&account=" + localKubeAccount
const localKubeWorkloads = projectBudgetRoot + "/assets/kubernetes-clusters/anchor-uid/workloads?account=" + localKubeAccount + "&region=" + localKubeSite

func TestAcceptanceKubernetesSite(t *testing.T) {
	db, api := setupBillingSummary(t)
	const profileRef = "fixture/dev-kube"
	register := func(account string) {
		t.Helper()
		scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
			`{"id":"`+account+`","provider":"kubernetes-site","credential_ref":"`+profileRef+`"}`, http.StatusCreated)
	}
	register(localKubeAccount)
	register("dev-kube-duplicate")
	verifyArgs := []string{"verify-kubernetes-site", "tenant", localKubeAccount}
	scanArgs := []string{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"}
	if !cloudmanager.ValidCommand(verifyArgs) || !cloudmanager.ValidCommand(scanArgs) {
		t.Fatal("Kubernetes site CLI commands are unavailable")
	}
	var offline, wrongAnchor atomic.Bool
	profile, path, requests := localKubernetesFixture(t, profileRef, &offline, &wrongAnchor)
	verify := func(account string) error {
		return cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", account}, path)
	}
	wrongAnchor.Store(true)
	if err := verify(localKubeAccount); !provider.IsFailure(err, provider.Unauthorized) {
		t.Fatalf("connected to a different Kubernetes cluster: %v", err)
	}
	wrongAnchor.Store(false)
	if err := verify(localKubeAccount); err != nil {
		t.Fatal(err)
	}
	profile.Site = "other-site"
	saveWorkloadProfile(t, path, profile)
	if err := verify("dev-kube-duplicate"); err == nil {
		t.Fatal("same anchor was registered in two sites")
	}
	profile.Site = localKubeSite
	saveWorkloadProfile(t, path, profile)
	if err := cloud.RunKubernetesSite(t.Context(), db, scanArgs, path); err != nil {
		t.Fatal(err)
	}
	response := scheduleResponse(t, api, http.MethodGet, localKubeInventory, summaryAdmin, "", "", http.StatusOK)
	var assets inventory.Assets
	testsupport.DecodeProjectData(t, response, &assets)
	if len(assets.Items) != 1 || assets.Items[0].ID != "anchor-uid" || assets.Items[0].Cluster == nil || assets.Items[0].Cluster.Version != "v1.31.4+k3s1" ||
		strings.Contains(response.Body.String(), workloadBearer) || strings.Contains(response.Body.String(), profile.Endpoint) {
		t.Fatalf("invalid cluster inventory: %+v", assets)
	}
	assertKubernetesSiteSchedules(t, db, api, profile, path, &offline, requests)
}

func localKubernetesFixture(t *testing.T, ref string, offline, wrongAnchor *atomic.Bool) (cloud.KubernetesSiteProfile, string, *atomic.Int32) {
	t.Helper()
	fixture := &workloadFixture{watch: func(w http.ResponseWriter, _ *http.Request, _ string) {
		writeWorkloadFixture(t, w, map[string]any{"type": "BOOKMARK",
			"object": map[string]any{"metadata": map[string]string{"resourceVersion": "4"}}})
	}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			fixture.calls.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/api/v1/namespaces/anchor" && wrongAnchor.Load() {
			w.Header().Set("Content-Type", "application/json")
			writeWorkloadFixture(t, w, map[string]any{"kind": "Namespace", "apiVersion": "v1", "metadata": map[string]string{"name": "anchor", "uid": "foreign-uid"}})
			return
		}
		if r.URL.Path == "/version" && r.Method == http.MethodGet && r.Header.Get("Authorization") == "Bearer "+workloadBearer {
			w.Header().Set("Content-Type", "application/json")
			writeWorkloadFixture(t, w, map[string]string{"gitVersion": "v1.31.4+k3s1"})
			return
		}
		fixture.serve(t, w, r)
	}))
	profile, path := saveLocalKubernetesFixture(t, ref, server)
	return profile, path, &fixture.calls
}

func saveLocalKubernetesFixture(t *testing.T, ref string, server *httptest.Server) (cloud.KubernetesSiteProfile, string) {
	t.Helper()
	t.Cleanup(server.Close)
	profile := cloud.KubernetesSiteProfile{Ref: ref, CredentialRevision: 2, Site: localKubeSite, Name: "Development K3s", Config: kubernetes.Config{
		Endpoint: server.URL, CA: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		Token: workloadBearer, IdentityNamespace: "anchor", IdentityUID: "anchor-uid", Namespaces: []string{"allowed"},
	}}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	return profile, path
}

func assertKubernetesSiteSchedules(t *testing.T, db *sql.DB, api http.Handler, profile cloud.KubernetesSiteProfile, path string,
	offline *atomic.Bool, requests *atomic.Int32,
) {
	t.Helper()
	const endpoint = projectBudgetRoot + "/cloud-accounts/" + localKubeAccount + "/inventory-schedules"
	add := func(path, region, kind, target string, status int) controller.Schedule {
		t.Helper()
		body := `{"region":"` + region + `","kind":"` + kind + `","target_id":"` + target + `","enabled":true,"interval_seconds":60}`
		w := scheduleResponse(t, api, http.MethodPost, path, summaryAdmin, "", body, status)
		if status == http.StatusCreated {
			return decodeSchedule(t, w)
		}
		return controller.Schedule{}
	}
	add(endpoint, "wrong-site", "kubernetes-cluster", "", http.StatusBadRequest)
	add(endpoint, localKubeSite, "kubernetes-workloads", "wrong-anchor", http.StatusBadRequest)
	add(endpoint, localKubeSite, "kubernetes-node-pools", "anchor-uid", http.StatusBadRequest)
	add(strings.Replace(endpoint, "/finance/", "/shared/", 1), localKubeSite, "kubernetes-cluster", "", http.StatusForbidden)
	add(endpoint, localKubeSite, "kubernetes-cluster", "", http.StatusCreated)
	watch := add(endpoint, localKubeSite, "kubernetes-workload-watch", "anchor-uid", http.StatusCreated)
	snapshot := add(endpoint, localKubeSite, "kubernetes-workloads", "anchor-uid", http.StatusCreated)
	execute := cloud.InventoryScheduleExecutor(db, map[string]string{profile.Ref: path}, nil)
	stop, wait := runManagedSchedule(t, db, execute)
	stopSchedules := sync.OnceFunc(func() { stop(); wait() })
	defer stopSchedules()
	waitSiteScheduleOutcome(t, db, snapshot.ID, "success")
	watchCtx, cancelWatch := context.WithCancel(t.Context())
	watchExit := make(chan error, 1)
	go func() { watchExit <- controller.NewStore(db).RunWorkloadWatch(watchCtx, execute) }()
	stopWatch := sync.OnceFunc(func() {
		cancelWatch()
		if err := awaitManagedSchedule(t, watchExit); err != nil {
			t.Error(err)
		}
	})
	defer stopWatch()
	waitSiteScheduleOutcome(t, db, watch.ID, "success")
	first := readSiteWorkloads(t, api, localKubeWorkloads, http.StatusOK)
	if first.Total != 2 || first.Snapshot == "" {
		t.Fatalf("standalone cluster has no workload snapshot: %+v", first)
	}
	readSiteWorkloads(t, api, strings.Replace(localKubeWorkloads, "/finance/", "/shared/", 1), http.StatusNotFound)
	offline.Store(true)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp() WHERE schedule_id=$1::bigint`, snapshot.ID)
	waitSiteScheduleOutcome(t, db, snapshot.ID, "failure")
	if later := readSiteWorkloads(t, api, localKubeWorkloads, http.StatusOK); later.Snapshot != first.Snapshot {
		t.Fatalf("outage changed the complete workload snapshot: %+v", later)
	}
	stopWatch()
	stopSchedules()
	before := requests.Load()
	stale := profile
	stale.CredentialRevision--
	saveWorkloadProfile(t, path, stale)
	if err := cloud.RunKubernetesSite(t.Context(), db, []string{"verify-kubernetes-site", "tenant", localKubeAccount}, path); err == nil || requests.Load() != before {
		t.Fatalf("stale binding sent a request: %v", err)
	}
}

func readSiteWorkloads(t *testing.T, api http.Handler, path string, status int) inventory.ClusterWorkloadsPage {
	t.Helper()
	w := scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", status)
	var result inventory.ClusterWorkloadsPage
	if status == http.StatusOK {
		testsupport.DecodeProjectData(t, w, &result)
	}
	return result
}

func waitSiteScheduleOutcome(t *testing.T, db *sql.DB, id, outcome string) {
	t.Helper()
	pitrWait(t, "site schedule outcome "+outcome, func(ctx context.Context) (bool, error) {
		var ok bool
		err := db.QueryRowContext(ctx, `SELECT COALESCE(last_outcome=$2,false) FROM cmp_inventory_schedules WHERE schedule_id=$1::bigint`, id, outcome).Scan(&ok)
		return ok, err
	})
}
