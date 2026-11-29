package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePublicCloudWorkloadIsolationEvidence(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadIsolationEvidence(t, cluster)
		})
	}
}

func testPublicCloudWorkloadIsolationEvidence(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-workload-isolation-read-token", "fixture-workload-isolation-reviewer-token"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_memberships SET role='viewer' WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')"); err != nil {
		t.Fatal(err)
	}
	bookmark := func(w http.ResponseWriter, _ *http.Request, _ string) {
		writeWorkloadFixture(t, w, map[string]any{"type": "BOOKMARK",
			"object": map[string]any{"metadata": map[string]string{"resourceVersion": "5"}}})
	}
	var unavailable atomic.Bool
	unavailable.Store(true)
	scan, _, profilePath, _, _ := prepareWorkloadFixture(t, db, cluster, &workloadFixture{watch: bookmark,
		mutation: func(http.ResponseWriter, *http.Request) bool {
			if unavailable.Load() {
				panic(http.ErrAbortHandler)
			}
			return false
		},
	})
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	healthy := &clusterFixture{vpcCreationFixture: vpcCreationFixture{vendor: cluster.vendor, account: cluster.account, region: cluster.region},
		id: cluster.assetID(1)}
	_, _, _, healthyPath, _ := prepareWorkloadFixture(t, db, healthy, &workloadFixture{watch: bookmark})
	var profile cloud.PublicCloudProfile
	if err := cloud.LoadPrivateProfile(profilePath, &profile); err != nil {
		t.Fatal(err)
	}
	profile.KubernetesWorkloads[healthy.region+"/"+healthy.id] = healthyPath
	saveWorkloadProfile(t, profilePath, profile)
	createSchedule := func(site *clusterFixture) int64 {
		t.Helper()
		var id int64
		if err := db.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
			VALUES ('tenant',$1,$2,'kubernetes-workload-watch',$3,60,clock_timestamp()+interval '1 hour') RETURNING schedule_id`,
			site.vendor, site.region, site.id).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	affectedID, healthyID := createSchedule(cluster), createSchedule(healthy)
	profiles := filepath.Join(t.TempDir(), "controller.json")
	saveWorkloadProfile(t, profiles, map[string]string{workloadRef: profilePath})
	var logs bytes.Buffer
	runRole := func(ctx context.Context, _ controller.Execute) error {
		return cloud.RunController(ctx, db, profiles, true, &logs)
	}
	faultAt := postgresDispatchTime(t, db)
	runClusterScheduleWith(t, db, affectedID, nil, "failure", 1, runRole)
	runClusterScheduleWith(t, db, healthyID, nil, "success", 0, runRole)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()+interval '1 hour' WHERE schedule_id=$1", healthyID); err != nil {
		t.Fatal(err)
	}
	faultEnded := postgresDispatchTime(t, db)
	unavailable.Store(false)
	runClusterScheduleWith(t, db, affectedID, nil, "success", 0, runRole)
	deadline := postgresDispatchTime(t, db)

	probe := newWorkloadStatusProbe(t, db, cluster, actor)
	revision := strings.Repeat("a", 40)
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, revision)
		probe.app.ServeHTTP(w, r)
	}))
	t.Cleanup(api.Close)
	logPath := filepath.Join(t.TempDir(), "dispatch.ndjson")
	if err := os.WriteFile(logPath, logs.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	coordinate := func(site *clusterFixture, id int64) map[string]string {
		return map[string]string{"region": site.region, "cluster": site.id, "schedule_id": strconv.FormatInt(id, 10)}
	}
	raw, err := json.Marshal(map[string]any{
		"version": 1, "tenant": "tenant", "project": "project", "account": cluster.vendor, "provider": cluster.vendor, "api_revision": revision,
		"fault_started_at": faultAt, "fault_ended_at": faultEnded, "recovery_deadline": deadline, "observed_since": faultEnded,
		"affected": coordinate(cluster, affectedID), "healthy": coordinate(healthy, healthyID), "healthy_min_successful_rounds": 1, "healthy_max_p95_ms": 10000,
		"expected_affected_workloads": []map[string]string{
			{"namespace": "allowed", "kind": "Deployment", "name": "billing", "uid": "uid-billing"},
			{"namespace": "allowed", "kind": "Deployment", "name": "payments", "uid": "uid-payments"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = commands.RunGovernanceClient(ctx, []string{"verify-cluster-watch-isolation", "tenant", "project", "--dispatch-log", logPath},
		api.URL, actor, bytes.NewReader(raw), &out, api.Client().Transport)
	var report struct {
		ThresholdMet     bool `json:"threshold_met"`
		HealthyRounds    int  `json:"healthy_successful_rounds"`
		AffectedClaims   int  `json:"affected_fault_window_claims"`
		AffectedFailures int  `json:"affected_fault_window_failed_rounds"`
		RecoveryRounds   int  `json:"affected_recovery_successful_rounds"`
	}
	if err != nil || json.Unmarshal(out.Bytes(), &report) != nil || !report.ThresholdMet ||
		report.HealthyRounds < 1 || report.AffectedClaims < 1 || report.AffectedFailures < 1 || report.RecoveryRounds < 1 {
		t.Fatalf("could not verify the complete watch isolation window: %s %v", out.String(), err)
	}
}
