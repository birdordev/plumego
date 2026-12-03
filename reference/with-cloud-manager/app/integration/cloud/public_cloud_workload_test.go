package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudClusterWorkloads(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testClusterWorkloads(t, cluster)
		})
	}
}

func testClusterWorkloads(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-workload-inventory-operator", "fixture-workload-inventory-reviewer"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	f := &workloadFixture{}
	scan, refresh, profilePath, kubePath, credentials := prepareWorkloadFixture(t, db, cluster, f)
	if err := refresh(); !errors.Is(err, inventory.ErrStale) || f.calls.Load() != 0 {
		t.Fatalf("refresh without a current parent used the cluster credential: %v", err)
	}
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	mismatch := credentials
	mismatch.CloudIdentity = "another-account"
	saveWorkloadProfile(t, kubePath, mismatch)
	if err := refresh(); !provider.IsFailure(err, provider.Unauthorized) || f.calls.Load() != 0 {
		t.Fatalf("misbound workload credential was used: %v", err)
	}
	saveWorkloadProfile(t, kubePath, credentials)

	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	get := func(project, query string, want int) inventory.ClusterWorkloadsPage {
		t.Helper()
		values := url.Values{"account": {cluster.vendor}, "region": {cluster.region}, "limit": {"1"}}
		r := httptest.NewRequest(http.MethodGet, "/v1/tenants/tenant/projects/"+project+"/assets/kubernetes-clusters/"+cluster.id+"/workloads?"+values.Encode()+query, nil)
		r.Header.Set("Authorization", "Bearer "+actor)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" ||
			strings.Contains(w.Body.String(), workloadBearer) || strings.Contains(w.Body.String(), workloadValue) {
			t.Fatalf("workload response status=%d want=%d cache=%s", w.Code, want, w.Header().Get("Cache-Control"))
		}
		var result inventory.ClusterWorkloadsPage
		if want == http.StatusOK {
			testsupport.DecodeProjectData(t, w, &result)
		}
		return result
	}
	get("project", "", http.StatusNotFound)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	first := get("project", "", http.StatusOK)
	if first.Snapshot == "" || len(first.Workloads) != 1 || first.Total != 2 || first.NextOffset != 1 {
		t.Fatalf("first workload page has wrong shape: %+v", first)
	}
	item := first.Workloads[0]
	if item.Name != "billing" || item.Namespace != "allowed" || item.Ready == nil || *item.Ready != 0 {
		t.Fatalf("workload row lost identity or known zero: %+v", item)
	}
	get("other", "", http.StatusNotFound)
	get("project", "&offset=1", http.StatusBadRequest)
	get("project", "&snapshot=", http.StatusBadRequest)
	after := "&snapshot=" + url.QueryEscape(first.Snapshot) + "&offset=" + strconv.Itoa(first.NextOffset)
	second := get("project", after, http.StatusOK)
	if len(second.Workloads) != 1 || second.Workloads[0].Name != "payments" || second.NextOffset != 0 {
		t.Fatalf("second workload page has wrong shape: %+v", second)
	}
	checkClusterWorkloadVerification(t, app, cluster, actor, first)
	var persisted string
	if err := db.QueryRowContext(ctx, "SELECT workloads::text FROM cmp_cluster_workloads").Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(persisted, workloadBearer) || strings.Contains(persisted, workloadValue) {
		t.Fatal("raw Kubernetes workload data reached storage")
	}
	f.mode.Store(workloadExpired)
	if err := refresh(); !provider.IsFailure(err, provider.ExpiredCursor) {
		t.Fatalf("expired continuation did not abort refresh: %v", err)
	}
	if get("project", "", http.StatusOK).Snapshot != first.Snapshot {
		t.Fatal("expired Kubernetes continuation replaced a complete snapshot")
	}

	var scheduleID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules
		(tenant_id,account_id,region,kind,target_id,interval_seconds,scheduled_at)
		VALUES ('tenant',$1,$2,'kubernetes-workloads',$3,300,clock_timestamp()-interval '1 hour') RETURNING schedule_id`,
		cluster.vendor, cluster.region, cluster.id).Scan(&scheduleID); err != nil {
		t.Fatal(err)
	}
	f.mode.Store(workloadChanged)
	execute := cloud.InventoryScheduleExecutor(db, map[string]string{workloadRef: profilePath}, nil)
	pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,tenant_id,account_id,region,api_class,min_interval_ms)
		VALUES ($1,'tenant',$1,$2,'identity',2)`, cluster.vendor, cluster.region)
	runClusterSchedule(t, db, scheduleID, execute, "success", 0)
	var consumed bool
	if err := db.QueryRowContext(ctx, `SELECT isfinite(next_at) FROM cmp_cloud_read_budgets
		WHERE (provider,tenant_id,account_id,region,api_class)=($1,'tenant',$1,$2,'identity')`, cluster.vendor, cluster.region).Scan(&consumed); err != nil || !consumed {
		t.Fatalf("scheduled workload inventory did not consume its shared identity allowance: %v", err)
	}
	got := get("project", "", http.StatusOK)
	if got.Snapshot == first.Snapshot || len(got.Workloads) != 1 || got.Workloads[0].Name != "billing-updated" {
		t.Fatalf("new workload snapshot not published: %+v", got)
	}
	get("project", after, http.StatusConflict)
	pitrExec(t, db, `UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '1 hour'
		WHERE (provider,tenant_id,account_id,region,api_class)=($1,'tenant',$1,$2,'identity')`, cluster.vendor, cluster.region)
	beforeLimit := f.calls.Load()
	if err := refresh(); !provider.IsFailure(err, provider.Throttled) || f.calls.Load() != beforeLimit {
		t.Fatalf("manual workload refresh bypassed the shared budget: %v", err)
	}
	if get("project", "", http.StatusOK).Snapshot != got.Snapshot {
		t.Fatal("locally throttled workload refresh replaced the complete snapshot")
	}
	pitrExec(t, db, `DELETE FROM cmp_cloud_read_budgets
		WHERE (provider,tenant_id,account_id,region,api_class)=($1,'tenant',$1,$2,'identity')`, cluster.vendor, cluster.region)
	f.mode.Store(workloadThrottled)
	runClusterSchedule(t, db, scheduleID, execute, "throttled", 1)
	if get("project", "", http.StatusOK).Snapshot != got.Snapshot {
		t.Fatal("throttled schedule replaced the complete workload snapshot")
	}
	checkWorkloadScheduleFreshness(t, db, scheduleID)

	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
		SELECT tenant_id,scope_id,$1,'other',2 FROM cmp_inventory_scopes WHERE kind='kubernetes-cluster'`, cluster.id); err != nil {
		t.Fatal(err)
	}
	get("project", "", http.StatusNotFound)
	get("other", "", http.StatusOK)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE tenant_id='tenant' AND account_id=$1`, cluster.vendor); err != nil {
		t.Fatal(err)
	}
	get("other", "", http.StatusNotFound)
	before := f.calls.Load()
	if err := refresh(); !provider.IsFailure(err, provider.Unauthorized) || before != f.calls.Load() {
		t.Fatalf("previous-generation Kubernetes credential was used: %v", err)
	}
}

func checkClusterWorkloadVerification(t *testing.T, app http.Handler, cluster *clusterFixture, actor string, first inventory.ClusterWorkloadsPage) {
	t.Helper()
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	expected := []provider.ClusterWorkload{
		{Namespace: "allowed", Kind: "Deployment", Name: "billing", UID: "uid-billing"},
		{Namespace: "allowed", Kind: "Deployment", Name: "payments", UID: "uid-payments"},
	}
	verify := func(project string) (string, error) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"version": 1, "tenant": "tenant", "project": project,
			"account": cluster.vendor, "region": cluster.region, "cluster": cluster.id,
			"observed_since": first.ObservedAt, "expected_workloads": expected})
		if err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		err = commands.RunGovernanceClient(t.Context(), []string{"verify-cluster-workloads", "tenant", project},
			server.URL, actor, bytes.NewReader(raw), &output, server.Client().Transport)
		return output.String(), err
	}
	output, err := verify("project")
	var report struct {
		Snapshot string `json:"snapshot"`
		Passed   bool   `json:"threshold_met"`
	}
	if err != nil || json.Unmarshal([]byte(output), &report) != nil || !report.Passed || report.Snapshot != first.Snapshot ||
		strings.Contains(output, workloadBearer) || strings.Contains(output, workloadValue) {
		t.Fatalf("CLI did not verify the project workload snapshot: %s %v", output, err)
	}
	output, err = verify("other")
	var status *projecthttp.StatusError
	if output != "" || !errors.As(err, &status) || status.Status != http.StatusNotFound {
		t.Fatalf("cross-project workload verification returned %q %v", output, err)
	}
	expected[1].UID = "wrong-generation-uid"
	output, err = verify("project")
	if err == nil || !strings.Contains(output, `"issues":["workload_set_mismatch"]`) || strings.Contains(output, "wrong-generation-uid") {
		t.Fatalf("different Kubernetes UID matched: %s %v", output, err)
	}
}

func checkWorkloadScheduleFreshness(t *testing.T, db *sql.DB, id int64) {
	t.Helper()
	ctx := t.Context()
	var success time.Time
	var retryDelayOK bool
	if err := db.QueryRowContext(ctx, `SELECT last_success_at,next_at>=last_finished_at+interval '45 seconds'
		FROM cmp_inventory_schedules WHERE schedule_id=$1`, id).Scan(&success, &retryDelayOK); err != nil {
		t.Fatal(err)
	}
	if success.IsZero() || !retryDelayOK {
		t.Fatalf("schedule success timestamp or Retry-After lost: %s %t", success, retryDelayOK)
	}
	for range 2 {
		if _, err := alerts.NewStore(db).EvaluateNext(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var stale int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_project_alerts
		WHERE rule='scan_stale' AND subject_id=$1`, strconv.FormatInt(id, 10)).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("recent targeted refresh produced a stale alert: count=%d error=%v", stale, err)
	}
}
