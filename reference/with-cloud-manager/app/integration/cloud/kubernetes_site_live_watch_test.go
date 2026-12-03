package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider/kubernetes"
)

const liveDeploymentCollection = "/apis/apps/v1/namespaces/" + liveKubernetesNamespace + "/deployments"

func TestAcceptanceLiveKubernetesSiteWorkloadWatch(t *testing.T) {
	fixture := loadLiveKubernetesFixture(t)
	if !fixture.VerifyWatch {
		t.Skip("live Kubernetes fixture lacks dedicated watch permissions")
	}
	reader := newLiveKubernetesReader(t, fixture.Reader)
	config, wire := liveKubernetesWatchProxy(t, fixture.Reader, reader.client.Transport)
	db, api, schedule, execute := prepareLiveKubernetesWatch(t, config)
	path := siteWorkloadURL(config.IdentityUID)

	stop := startLiveKubernetesWatch(t, db, execute)
	initial := wire.next(t)
	initial.reply <- passLiveWatch
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	baseline := waitLiveWatchReplicas(t, api, path, "", 1)
	readSiteWorkloads(t, api, strings.Replace(path, "/finance/", "/shared/", 1), http.StatusNotFound)

	interrupted := wire.next(t)
	interrupted.reply <- interruptLiveWatch
	waitSiteScheduleOutcome(t, db, schedule.ID, "failure")
	stop()
	var reason string
	if err := db.QueryRowContext(t.Context(), `SELECT COALESCE(last_failure_reason,'') FROM cmp_inventory_schedules
		WHERE schedule_id=$1::bigint`, schedule.ID).Scan(&reason); err != nil || reason != "transient" {
		t.Fatalf("interrupted watch failure reason = %q, error = %v", reason, err)
	}
	if current := readSiteWorkloads(t, api, path, http.StatusOK); current.Snapshot != baseline {
		t.Fatal("interrupted watch replaced the published snapshot")
	}

	changeLiveWatchReplicas(t, reader, fixture.WriterToken, 2)
	startLiveKubernetesWatch(t, db, execute)
	resumed := wire.next(t)
	if resumed.version != interrupted.version || wire.deploymentLists.Load() != 1 || wire.otherLists.Load() != 4 {
		t.Fatal("watch did not resume from the persisted cursor without listing")
	}
	resumed.reply <- passLiveWatch
	afterResume := waitLiveWatchReplicas(t, api, path, baseline, 2)

	expired := wire.next(t)
	changeLiveWatchReplicas(t, reader, fixture.WriterToken, 1)
	expired.reply <- expireLiveWatch
	relisted := wire.next(t)
	if relisted.version == expired.version || wire.deploymentLists.Load() != 2 || wire.otherLists.Load() != 4 {
		t.Fatal("expired cursor did not trigger a fresh list for just the affected collection")
	}
	relisted.reply <- passLiveWatch
	waitLiveWatchReplicas(t, api, path, afterResume, 1)
	readSiteWorkloads(t, api, strings.Replace(path, "/finance/", "/shared/", 1), http.StatusNotFound)
}

func prepareLiveKubernetesWatch(t *testing.T, config kubernetes.Config) (*sql.DB, http.Handler, controller.Schedule, controller.Execute) {
	t.Helper()
	db, api := setupBillingSummary(t)
	const ref = "fixture/watch"
	profile := cloud.KubernetesSiteProfile{Ref: ref, Site: localKubeSite, Name: "K3s acceptance",
		CredentialRevision: 2, Config: config}
	path := filepath.Join(t.TempDir(), "site.json")
	saveWorkloadProfile(t, path, profile)
	scheduleResponse(t, api, http.MethodPost, projectBudgetRoot+"/cloud-accounts", summaryAdmin, "",
		`{"id":"`+localKubeAccount+`","provider":"kubernetes-site","credential_ref":"`+ref+`"}`, http.StatusCreated)
	for _, args := range [][]string{
		{"verify-kubernetes-site", "tenant", localKubeAccount},
		{"scan-kubernetes-site", "tenant", localKubeAccount, localKubeSite, "kubernetes-cluster"},
	} {
		if err := cloud.RunKubernetesSite(t.Context(), db, args, path); err != nil {
			t.Fatal(err)
		}
	}
	body := fmt.Sprintf(`{"kind":"kubernetes-workload-watch","region":%q,"target_id":%q,"interval_seconds":60,"enabled":true}`,
		localKubeSite, config.IdentityUID)
	schedule := decodeSchedule(t, scheduleResponse(t, api, http.MethodPost, siteWriteAccountPath+"/inventory-schedules",
		summaryAdmin, "", body, http.StatusCreated))
	return db, api, schedule, cloud.InventoryScheduleExecutor(db, map[string]string{ref: path}, nil)
}

func startLiveKubernetesWatch(t *testing.T, db *sql.DB, execute controller.Execute) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- controller.NewStore(db).RunWorkloadWatch(ctx, execute) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := awaitManagedSchedule(t, done); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return stop
}

func waitLiveWatchReplicas(t *testing.T, api http.Handler, path, previous string, want int) string {
	t.Helper()
	var snapshot string
	pitrWait(t, fmt.Sprintf("published watch snapshot with %d replicas", want), func(context.Context) (bool, error) {
		page := readSiteWorkloads(t, api, path, http.StatusOK)
		if page.Snapshot == "" || page.Snapshot == previous {
			return false, nil
		}
		for _, item := range page.Workloads {
			if item.Kind == "Deployment" && item.Name == liveKubernetesWorkload && item.Namespace == liveKubernetesNamespace &&
				item.Desired != nil && *item.Desired == want {
				snapshot = page.Snapshot
				return true, nil
			}
		}
		return false, nil
	})
	return snapshot
}

func changeLiveWatchReplicas(t *testing.T, reader liveKubernetesReader, token string, replicas int) {
	t.Helper()
	path := liveDeploymentCollection + "/" + liveKubernetesWorkload + "/scale"
	var scale struct {
		Kind       string          `json:"kind"`
		APIVersion string          `json:"apiVersion"`
		Metadata   json.RawMessage `json:"metadata"`
		Spec       struct {
			Replicas int `json:"replicas"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(reader.read(t, path, http.StatusOK), &scale); err != nil || len(scale.Metadata) == 0 {
		t.Fatal("could not read the acceptance Deployment scale")
	}
	scale.Spec.Replicas = replicas
	body, err := json.Marshal(scale)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, reader.endpoint+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := reader.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("acceptance Deployment scale update returned HTTP %d", response.StatusCode)
	}
}

type liveWatchReply uint8

const (
	passLiveWatch liveWatchReply = iota
	interruptLiveWatch
	expireLiveWatch
)

type liveWatchRequest struct {
	version string
	reply   chan liveWatchReply
}

type liveWatchTraffic struct {
	deploymentLists, otherLists atomic.Int32
	requests                    chan liveWatchRequest
}

func (traffic *liveWatchTraffic) next(t *testing.T) liveWatchRequest {
	t.Helper()
	select {
	case request := <-traffic.requests:
		if request.version == "" || request.version == "0" {
			t.Fatal("watch did not send a collection cursor")
		}
		return request
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for a Deployment watch request")
		return liveWatchRequest{}
	}
}

func liveKubernetesWatchProxy(t *testing.T, config kubernetes.Config, transport http.RoundTripper) (kubernetes.Config, *liveWatchTraffic) {
	t.Helper()
	upstream, err := url.Parse(config.Endpoint)
	if err != nil {
		t.Fatal("invalid Kubernetes acceptance endpoint")
	}
	wire := &liveWatchTraffic{requests: make(chan liveWatchRequest)}
	proxy := &httputil.ReverseProxy{
		Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(upstream) },
		Transport: transport,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				http.Error(w, "Kubernetes test upstream unavailable", http.StatusBadGateway)
			}
		},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodGet {
			t.Error("workload watch used a write method")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if query.Get("limit") != "" {
			if r.URL.Path == liveDeploymentCollection {
				wire.deploymentLists.Add(1)
			} else {
				wire.otherLists.Add(1)
			}
		}
		if r.URL.Path == liveDeploymentCollection && query.Get("watch") == "true" && !wire.respond(w, r, query.Get("resourceVersion")) {
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	config.Endpoint = server.URL
	config.CA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return config, wire
}

func (wire *liveWatchTraffic) respond(w http.ResponseWriter, r *http.Request, version string) bool {
	request := liveWatchRequest{version: version, reply: make(chan liveWatchReply, 1)}
	select {
	case wire.requests <- request:
	case <-r.Context().Done():
		return false
	}
	select {
	case reply := <-request.reply:
		switch reply {
		case passLiveWatch:
			return true
		case interruptLiveWatch:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{"))
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		case expireLiveWatch:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Expired","code":410}`))
		}
	case <-r.Context().Done():
	}
	return false
}
