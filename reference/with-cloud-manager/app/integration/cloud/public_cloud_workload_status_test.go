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

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/inventory"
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
