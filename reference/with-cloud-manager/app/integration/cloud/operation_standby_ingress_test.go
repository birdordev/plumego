package cloudtest

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/gateway"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceOperationStandbyIngress(t *testing.T) {
	binary := os.Getenv("CLOUD_MANAGER_TEST_STANDBY_BINARY")
	if binary == "" {
		t.Skip("provide CLOUD_MANAGER_TEST_STANDBY_BINARY to run the process and ingress drill")
	}
	revision := cleanCandidateBuildRevision(t, binary)
	primary, standby, _ := newPITRClusters(t)
	source := primary.start(t)
	cloud := seedPITRPower(t, source)
	pitrExec(t, source, `CREATE ROLE admission_reader LOGIN;
		GRANT USAGE ON SCHEMA public TO admission_reader;
		GRANT SELECT ON cmp_instance_operations, cmp_operation_batches, cmp_operation_batch_items, cmp_operation_approval_batches TO admission_reader`)
	replica := startCloudFailoverStandby(t, primary, standby, source)

	writer := failoverURL(t, primary)
	settings := writer.Query()
	settings.Set("synchronous_commit", "local")
	writer.RawQuery = settings.Encode()
	reader := failoverURL(t, standby)
	reader.User = url.User("admission_reader")
	ingress := startStandbyIngress(t, binary, writer.String(), reader.String())
	waitStandbyIngress(t, ingress, "/readyz", http.StatusOK)

	input, err := json.Marshal(operations.Input{Account: cloud.provider, Region: cloud.region, AssetID: cloud.instance, Action: "start"})
	if err != nil {
		t.Fatal(err)
	}
	pauseArchiveWitness(t, replica)
	rejected := sendStandbyIngressOperation(t, ingress, input, http.StatusServiceUnavailable)
	if rejected.Header.Get("Location") != "" || len(rejected.Header.Values(models.OperationReceiptAssuranceHeader)) != 0 {
		t.Fatal("unverified response exposed receipt evidence through the gateway")
	}
	if err := rejected.Body.Close(); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := source.QueryRowContext(t.Context(), "SELECT operation_id FROM cmp_instance_operations").Scan(&id); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, replica, "SELECT pg_wal_replay_resume()")
	pitrWait(t, "the ingress operation to replay on the standby", func(ctx context.Context) (bool, error) {
		var found bool
		err := replica.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM cmp_instance_operations WHERE operation_id=$1)", id).Scan(&found)
		return found, err
	})

	accepted := sendStandbyIngressOperation(t, ingress, input, http.StatusAccepted)
	defer func() { _ = accepted.Body.Close() }()
	if got := accepted.Header.Values(models.OperationReceiptAssuranceHeader); !slices.Equal(got, []string{models.OperationReceiptStandbyAssurance}) {
		t.Fatalf("gateway did not preserve exactly one standby receipt marker: %v", got)
	}
	var revisions []string
	if revision != "" {
		revisions = []string{revision}
	}
	if got := accepted.Header.Values(models.BuildRevisionHeader); !slices.Equal(got, revisions) {
		t.Fatalf("gateway did not preserve the process build revision: %v", got)
	}
	var response struct{ Data operations.Operation }
	if err := json.NewDecoder(accepted.Body).Decode(&response); err != nil {
		t.Fatal(err)
	}
	var durableCreatedAt time.Time
	err = replica.QueryRowContext(t.Context(), `SELECT created_at FROM cmp_instance_operations
		WHERE pg_is_in_recovery() AND (tenant_id,project_id,operation_id)=('tenant','project',$1)`, id).Scan(&durableCreatedAt)
	if err != nil || response.Data.ID != id || !response.Data.CreatedAt.Equal(durableCreatedAt) {
		t.Fatalf("gateway returned a different receipt from the one verified on the standby: err=%v", err)
	}
	if got := accepted.Header.Get("Location"); got != rolloutOperations+"/"+id {
		t.Fatalf("gateway returned the wrong receipt location: %q", got)
	}

	reader = failoverURL(t, primary)
	reader.User = url.User("admission_reader")
	wrongRole := startStandbyIngress(t, binary, writer.String(), reader.String())
	waitStandbyIngress(t, wrongRole, "/healthz", http.StatusOK)
	waitStandbyIngress(t, wrongRole, "/readyz", http.StatusServiceUnavailable)
	rejected = sendStandbyIngressOperation(t, wrongRole, input, http.StatusServiceUnavailable)
	defer func() { _ = rejected.Body.Close() }()
	if len(rejected.Header.Values(models.OperationReceiptAssuranceHeader)) != 0 {
		t.Fatal("primary-only witness produced receipt evidence through the gateway")
	}
	var count int
	if err := source.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_instance_operations").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one durable admission after retry: rows=%d err=%v", count, err)
	}
}

func startStandbyIngress(t *testing.T, binary, writer, reader string) *httptest.Server {
	t.Helper()
	address := rolloutAddress(t)
	env := append(rolloutProcessEnv(writer, address), "CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL="+reader)
	_, logPath := startRolloutProcess(t, binary, "api", env)
	api := rolloutAPI{address: address, logPath: logPath, client: &http.Client{Timeout: 3 * time.Second}}
	api.waitProbe(t, "/healthz", http.StatusOK)
	api.client.CloseIdleConnections()

	proxy, err := gateway.NewGateway(gateway.GatewayConfig{Targets: []string{"http://" + address}, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	ingress := httptest.NewTLSServer(proxy)
	t.Cleanup(ingress.Close)
	return ingress
}

func waitStandbyIngress(t *testing.T, ingress *httptest.Server, path string, want int) {
	t.Helper()
	pitrWait(t, "ingress readiness at "+path, func(ctx context.Context) (bool, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, ingress.URL+path, nil)
		if err != nil {
			return false, err
		}
		response, err := ingress.Client().Do(request)
		if err != nil {
			return false, err
		}
		return response.StatusCode == want, response.Body.Close()
	})
}

func sendStandbyIngressOperation(t *testing.T, ingress *httptest.Server, payload []byte, want int) *http.Response {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, ingress.URL+rolloutOperations, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+pitrServiceToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "standby-ingress-retry")
	request.Header.Set("If-Match", `"1"`)
	request.Header.Set(models.OperationReceiptAssuranceHeader, models.OperationReceiptStandbyAssurance)
	response, err := ingress.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != want {
		_ = response.Body.Close()
		t.Fatalf("gateway returned status %d, want %d", response.StatusCode, want)
	}
	return response
}

func cleanCandidateBuildRevision(t *testing.T, binary string) string {
	t.Helper()
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	settings := make(map[string]string, len(info.Settings))
	for _, setting := range info.Settings {
		settings[setting.Key] = setting.Value
	}
	revision := settings["vcs.revision"]
	if settings["vcs"] == "git" && settings["vcs.modified"] == "false" && models.ValidBuildRevision(revision) {
		return revision
	}
	return ""
}
