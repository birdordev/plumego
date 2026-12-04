package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider/kubernetes"
)

const liveHealthySiteFixtureEnv = "CLOUD_MANAGER_TEST_KUBERNETES_HEALTHY_SITE_FIXTURE"

func TestAcceptanceLiveKubernetesSitesWatchIsolation(t *testing.T) {
	healthyPath := os.Getenv(liveHealthySiteFixtureEnv)
	if healthyPath == "" || os.Getenv(workloadControllerTestBinary) == "" {
		t.Skip("requires two dedicated K3s fixtures and a clean workload controller build")
	}
	affected := loadLiveKubernetesFixture(t)
	healthy := readLiveKubernetesFixture(t, healthyPath)
	if affected.Reader.Endpoint == healthy.Reader.Endpoint || affected.Reader.IdentityUID == healthy.Reader.IdentityUID {
		t.Fatal("watch isolation requires two independent clusters")
	}
	expected := liveIsolationWorkload(t, affected.Reader)
	db, api := setupBillingSummary(t)
	process := readWorkloadControllerProcess(t, db)
	versionSince := postgresDispatchTime(t, db)
	var fault atomic.Bool
	started, fail := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(fail) })
	t.Cleanup(release)
	affectedConfig := proxyLiveIsolationFault(t, affected.Reader, &fault, started, fail)
	affectedPlan, affectedRef, affectedProfile := addLiveIsolationSite(t, db, api, "isolated-affected", affectedConfig)
	healthyPlan, healthyRef, healthyProfile := addLiveIsolationSite(t, db, api, "isolated-healthy", healthy.Reader)
	profiles := filepath.Join(t.TempDir(), "profiles.json")
	saveWorkloadProfile(t, profiles, map[string]string{affectedRef: affectedProfile, healthyRef: healthyProfile})
	faultStarted := postgresDispatchTime(t, db)
	fault.Store(true)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp() WHERE schedule_id IN ($1::bigint,$2::bigint)`, affectedPlan, healthyPlan)
	env := append(rolloutProcessEnv(process.dsn, ""), "CLOUD_MANAGER_CONTROLLER_PROFILES="+profiles, "CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG=1")
	stop, logPath := startRolloutProcess(t, process.binary, "workload-controller", env)
	select {
	case <-started:
	case <-time.After(25 * time.Second):
		t.Fatal("the controller did not attempt to contact the isolated API Server")
	}
	waitSiteScheduleOutcome(t, db, healthyPlan, "success")
	var stillBlocked bool
	err := db.QueryRowContext(t.Context(), `SELECT last_outcome IS NULL AND lease_until>clock_timestamp()
		FROM cmp_inventory_schedules WHERE schedule_id=$1::bigint`, affectedPlan).Scan(&stillBlocked)
	if err != nil || !stillBlocked {
		t.Fatalf("healthy watch did not publish while the other site's connection was held: %v", err)
	}
	release()
	waitSiteScheduleOutcome(t, db, affectedPlan, "failure")
	faultEnd := postgresDispatchTime(t, db)
	fault.Store(false)
	execBillingSummary(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp() WHERE schedule_id=$1::bigint`, affectedPlan)
	waitSiteScheduleOutcome(t, db, affectedPlan, "success")
	stop()
	recoveryDeadline := postgresDispatchTime(t, db)

	server := startRolloutAPI(t, process.binary, process.dsn, rolloutAddress(t))
	manifest, err := json.Marshal(map[string]any{
		"version": 1, "tenant": "tenant", "project": "finance", "provider": "kubernetes-site",
		"account": "isolated-affected", "healthy_account": "isolated-healthy",
		"api_revision": process.revision, "controller_revision": process.revision,
		"kubernetes_version": affected.GitVersion, "healthy_kubernetes_version": healthy.GitVersion,
		"cluster_version_observed_since": versionSince, "fault_started_at": faultStarted, "fault_ended_at": faultEnd,
		"recovery_deadline": recoveryDeadline, "observed_since": faultEnd, "healthy_min_successful_rounds": 1, "healthy_max_p95_ms": 10000,
		"healthy":                     map[string]string{"region": "isolated-healthy", "cluster": healthy.Reader.IdentityUID, "schedule_id": healthyPlan},
		"affected":                    map[string]string{"region": "isolated-affected", "cluster": affected.Reader.IdentityUID, "schedule_id": affectedPlan},
		"expected_affected_workloads": []map[string]string{expected},
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = commands.RunGovernanceClient(t.Context(), []string{"verify-cluster-watch-isolation", "tenant", "finance", "--dispatch-log", logPath},
		"http://"+server.address, summaryViewer, bytes.NewReader(manifest), &output, server.client.Transport)
	var report struct {
		Passed         bool   `json:"threshold_met"`
		HealthyAccount string `json:"healthy_account"`
		HealthyRounds  int    `json:"healthy_successful_rounds"`
		FailedRounds   int    `json:"affected_fault_window_failed_rounds"`
		RecoveryRounds int    `json:"affected_recovery_successful_rounds"`
	}
	if err != nil || json.Unmarshal(output.Bytes(), &report) != nil || !report.Passed || report.HealthyAccount != "isolated-healthy" ||
		report.HealthyRounds < 1 || report.FailedRounds != 1 || report.RecoveryRounds < 1 {
		t.Fatalf("live watch isolation evidence was not verified: %s (%v)", output.String(), err)
	}
}

func liveIsolationWorkload(t *testing.T, cfg kubernetes.Config) map[string]string {
	t.Helper()
	client, err := kubernetes.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	items, err := client.ReadWorkloads(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != "Deployment" || items[0].Name != liveKubernetesWorkload || items[0].Namespace != liveKubernetesNamespace {
		t.Fatal("isolation fixture requires exactly the dedicated Deployment")
	}
	item := items[0]
	return map[string]string{"namespace": item.Namespace, "kind": item.Kind, "name": item.Name, "uid": item.UID}
}

func proxyLiveIsolationFault(t *testing.T, cfg kubernetes.Config, fault *atomic.Bool, started chan<- struct{}, fail <-chan struct{}) kubernetes.Config {
	t.Helper()
	upstream, err := url.Parse(cfg.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.Transport = newLiveKubernetesReader(t, cfg).client.Transport
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fault.Load() {
			proxy.ServeHTTP(w, r)
			return
		}
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-fail:
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	cfg.Endpoint = server.URL
	cfg.CA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return cfg
}

func addLiveIsolationSite(t *testing.T, db *sql.DB, api http.Handler, name string, cfg kubernetes.Config) (schedule, ref, path string) {
	t.Helper()
	ref, path = "fixture/"+name, filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, cloud.KubernetesSiteProfile{Ref: ref, Site: name, CredentialRevision: 2, Config: cfg})
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		fmt.Sprintf(`{"id":%q,"provider":"kubernetes-site","credential_ref":%q}`, name, ref), http.StatusCreated)
	for _, args := range [][]string{{"verify-kubernetes-site", "tenant", name}, {"scan-kubernetes-site", "tenant", name, name, "kubernetes-cluster"}} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	pathAPI := projectBudgetRoot + "/cloud-accounts/" + name + "/inventory-schedules"
	response := scheduleResponse(t, api, http.MethodPost, pathAPI, summaryAdmin, "",
		fmt.Sprintf(`{"kind":"kubernetes-workload-watch","region":%q,"target_id":%q,"interval_seconds":60,"enabled":true}`, name, cfg.IdentityUID), http.StatusCreated)
	return decodeSchedule(t, response).ID, ref, path
}
