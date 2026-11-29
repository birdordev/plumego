package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type workloadStatusProbe struct {
	app     http.Handler
	cluster *clusterFixture
	token   string
}

func newWorkloadStatusProbe(t *testing.T, db *sql.DB, cluster *clusterFixture, token string) workloadStatusProbe {
	t.Helper()
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	return workloadStatusProbe{app: app, cluster: cluster, token: token}
}

func (p workloadStatusProbe) read(t *testing.T, project, suffix string, want int) inventory.ClusterWorkloadStatus {
	t.Helper()
	params := url.Values{"account": {p.cluster.vendor}, "region": {p.cluster.region}}
	path := "/v1/tenants/tenant/projects/" + project + "/assets/kubernetes-clusters/" + p.cluster.id + "/workloads/status?" + params.Encode() + suffix
	response := scheduleResponse(t, p.app, http.MethodGet, path, p.token, "", "", want)
	if response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), workloadBearer) ||
		strings.Contains(response.Body.String(), workloadValue) || strings.Contains(response.Body.String(), "watch_versions") {
		t.Fatal("workload status exposed private transport or checkpoint data")
	}
	var status inventory.ClusterWorkloadStatus
	if want == http.StatusOK {
		testsupport.DecodeProjectData(t, response, &status)
	}
	return status
}

func (p workloadStatusProbe) checkCLI(t *testing.T, snapshot string) {
	t.Helper()
	server := httptest.NewTLSServer(p.app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunAssetsClient(t.Context(), []string{"cluster-workload-status", "tenant", "project", p.cluster.id,
		"--account", p.cluster.vendor, "--region", p.cluster.region}, server.URL, p.token, &output, server.Client().Transport)
	var status inventory.ClusterWorkloadStatus
	if err != nil || json.Unmarshal(output.Bytes(), &status) != nil || status.State != "observing" || status.Snapshot == nil ||
		status.Snapshot.ID != snapshot || status.Snapshot.WatchRoundStartedAt == nil {
		t.Fatalf("CLI failed to read the current workload status: %s %v", output.String(), err)
	}
}

func (p workloadStatusProbe) verifyWatch(t *testing.T, snapshot inventory.ClusterSnapshotInfo, since time.Time, suffix, issue string) {
	t.Helper()
	revision := strings.Repeat("a", 40)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		p.app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	expected := []provider.ClusterWorkload{
		{Namespace: "allowed", Kind: "Deployment", Name: "billing" + suffix, UID: "uid-billing" + suffix},
		{Namespace: "allowed", Kind: "Deployment", Name: "payments" + suffix, UID: "uid-payments" + suffix},
	}
	raw, err := json.Marshal(map[string]any{
		"version": 1, "tenant": "tenant", "project": "project", "account": p.cluster.vendor,
		"region": p.cluster.region, "cluster": p.cluster.id, "api_revision": revision,
		"observed_since": snapshot.ObservedAt, "watch_round_since": since, "expected_workloads": expected,
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = commands.RunGovernanceClient(t.Context(), []string{"verify-cluster-workloads", "tenant", "project"},
		server.URL, p.token, bytes.NewReader(raw), &output, server.Client().Transport)
	var report struct {
		Snapshot   string     `json:"snapshot"`
		ObservedAt time.Time  `json:"observed_at"`
		Started    *time.Time `json:"watch_round_started_at"`
		Passed     bool       `json:"threshold_met"`
		Issues     []string   `json:"issues"`
	}
	passed := issue == ""
	if (err == nil) != passed || json.Unmarshal(output.Bytes(), &report) != nil || report.Passed != passed ||
		report.Snapshot != snapshot.Snapshot || !report.ObservedAt.Equal(snapshot.ObservedAt) ||
		strings.Contains(output.String(), "uid-payments") || strings.Contains(output.String(), workloadBearer) {
		t.Fatalf("unexpected CLI watch evidence: %s %v", output.String(), err)
	}
	if passed && (report.Started == nil || report.Started.Before(since)) {
		t.Fatalf("watch reported success without the committed round: %s", output.String())
	}
	if !passed && (len(report.Issues) != 1 || report.Issues[0] != issue) {
		t.Fatalf("unexpected watch failure: %s", output.String())
	}
}
