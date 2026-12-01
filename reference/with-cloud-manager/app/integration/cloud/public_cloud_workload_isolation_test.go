package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const workloadIsolationKubernetesVersion = "1.30.4"

func TestAcceptancePublicCloudWorkloadIsolationEvidence(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadIsolationEvidence(t, cluster)
		})
	}
}

func testPublicCloudWorkloadIsolationEvidence(t *testing.T, cluster *clusterFixture) {
	ctx, db := t.Context(), dbtest.Open(t)
	process := readWorkloadControllerProcess(t, db)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-workload-isolation-project-token", "fixture-workload-isolation-reviewer-token"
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
	scaler := &scaleFixture{}
	scan, _, profilePath, _, writer := prepareWorkloadFixture(t, db, cluster, &workloadFixture{watch: bookmark,
		mutation: func(w http.ResponseWriter, r *http.Request) bool {
			if unavailable.Load() {
				panic(http.ErrAbortHandler)
			}
			return scaler.serve(t, w, r)
		},
	})
	versionSince := postgresDispatchTime(t, db)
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
		if process.binary != "" {
			return process.run(ctx, profiles, &logs)
		}
		return cloud.RunController(ctx, db, profiles, true, &logs)
	}
	faultAt := postgresDispatchTime(t, db)
	runClusterScheduleWith(t, db, affectedID, nil, "failure", 1, runRole)
	faultOnlyLog := bytes.Clone(logs.Bytes())
	runClusterScheduleWith(t, db, healthyID, nil, "success", 0, runRole)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_inventory_schedules SET next_at=clock_timestamp()+interval '1 hour' WHERE schedule_id=$1", healthyID); err != nil {
		t.Fatal(err)
	}
	faultEnded := postgresDispatchTime(t, db)
	unavailable.Store(false)
	runClusterScheduleWith(t, db, affectedID, nil, "success", 0, runRole)
	deadline := postgresDispatchTime(t, db)

	probe := newWorkloadStatusProbe(t, db, cluster, actor)
	revision := process.revision
	if revision == "" {
		revision = strings.Repeat("a", 40)
	}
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
	manifest := map[string]any{
		"version": 1, "tenant": "tenant", "project": "project", "account": cluster.vendor, "provider": cluster.vendor, "api_revision": revision,
		"kubernetes_version":             workloadIsolationKubernetesVersion,
		"cluster_version_observed_since": versionSince,
		"fault_started_at":               faultAt, "fault_ended_at": faultEnded, "recovery_deadline": deadline, "observed_since": faultEnded,
		"affected": coordinate(cluster, affectedID), "healthy": coordinate(healthy, healthyID), "healthy_min_successful_rounds": 1, "healthy_max_p95_ms": 10000,
		"expected_affected_workloads": []map[string]string{
			{"namespace": "allowed", "kind": "Deployment", "name": "billing", "uid": "uid-billing"},
			{"namespace": "allowed", "kind": "Deployment", "name": "payments", "uid": "uid-payments"},
		},
	}
	if process.revision != "" {
		manifest["controller_revision"] = process.revision
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	var out bytes.Buffer
	err = commands.RunGovernanceClient(ctx, []string{"verify-cluster-watch-isolation", "tenant", "project", "--dispatch-log", logPath},
		api.URL, actor, bytes.NewReader(raw), &out, api.Client().Transport)
	var report struct {
		ThresholdMet      bool `json:"threshold_met"`
		HealthyRounds     int  `json:"healthy_successful_rounds"`
		AffectedClaims    int  `json:"affected_fault_window_claims"`
		AffectedFailures  int  `json:"affected_fault_window_failed_rounds"`
		RecoveryRounds    int  `json:"affected_recovery_successful_rounds"`
		RecoveredSnapshot struct {
			ID             string                              `json:"id"`
			ClusterVersion inventory.ClusterVersionObservation `json:"cluster_version"`
		} `json:"recovered_snapshot"`
		AffectedSnapshot string `json:"affected_snapshot"`
	}
	if err != nil || json.Unmarshal(out.Bytes(), &report) != nil || !report.ThresholdMet ||
		report.HealthyRounds < 1 || report.AffectedClaims < 1 || report.AffectedFailures < 1 || report.RecoveryRounds < 1 ||
		report.RecoveredSnapshot.ID == "" || report.RecoveredSnapshot.ID != report.AffectedSnapshot ||
		report.RecoveredSnapshot.ClusterVersion.Version != workloadIsolationKubernetesVersion ||
		report.RecoveredSnapshot.ClusterVersion.ObservedAt.Before(versionSince) {
		t.Fatalf("could not verify the complete watch isolation window: %s %v", out.String(), err)
	}
	if process.binary == "" {
		t.Run("signed-release", func(t *testing.T) {
			t.Skip("provide " + workloadControllerTestBinary + " for the signed release check")
		})
		return
	}

	writerPath := filepath.Join(t.TempDir(), "scale-writer.json")
	writer.Token = scaleFixtureBearer
	saveWorkloadProfile(t, writerPath, cloud.WorkloadScaleProfile{ClusterWorkloadProfile: writer, MaxReplicas: 8})
	profile.KubernetesWorkloadWriters = map[string]string{cluster.region + "/" + cluster.id: writerPath}
	saveWorkloadProfile(t, profilePath, profile)
	confirmed := scaleAfterWatchRecovery(t, db, api, profiles, actor, reviewer, cluster, report.AffectedSnapshot)
	if scaler.writes.Load() != 1 || scaler.replicas.Load() != 4 {
		t.Fatalf("expected one recovered scale to 4, got %d writes and %d replicas", scaler.writes.Load(), scaler.replicas.Load())
	}
	archive := workloadIsolationReleaseFixture{Revision: revision, Manifest: raw, DispatchLog: bytes.Clone(logs.Bytes()),
		FaultResult: []byte(`{"fixture":"Kubernetes TLS request aborted on affected cluster"}`)}
	runClusterScheduleWith(t, db, affectedID, nil, "success", 0, runRole)
	current := probe.read(t, "project", "", http.StatusOK).Snapshot
	if current == nil || current.ID == report.RecoveredSnapshot.ID {
		t.Fatal("the scale and following watch round did not advance the live snapshot")
	}
	releaseUntil := postgresDispatchTime(t, db)
	verifyWorkloadIsolationRelease(t, api, actor, confirmed, versionSince, releaseUntil, archive, report.RecoveredSnapshot.ID, current.ID, "")
	incomplete := archive
	incomplete.DispatchLog = faultOnlyLog
	verifyWorkloadIsolationRelease(t, api, actor, confirmed, versionSince, releaseUntil, incomplete, "", current.ID, "affected_recovery_round_missing")
	cluster.changed.Store(true)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	verifyWorkloadIsolationRelease(t, api, actor, confirmed, versionSince, releaseUntil, archive, report.RecoveredSnapshot.ID,
		current.ID, "affected_cluster_version_unverified")
}

func scaleAfterWatchRecovery(t *testing.T, db *sql.DB, api *httptest.Server, profiles, actor, reviewer string,
	cluster *clusterFixture, snapshot string,
) operations.Operation {
	t.Helper()
	const base = "/v1/tenants/tenant/projects/project/"
	pitrExec(t, db, `UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	stop := startWorkloadScaleWorker(t, db, profiles)
	defer stop()
	input := operations.WorkloadScaleInput{Account: cluster.vendor, Region: cluster.region, AssetID: cluster.id, Snapshot: snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: "Deployment", Name: "billing"}, Replicas: new(4)}
	var accepted operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, api.Config.Handler, http.MethodPost, base+"kubernetes-workloads/scale", actor,
		"scale-after-watch-recovery", `"1"`, input, http.StatusAccepted), &accepted)
	operationPath := base + "operations/" + accepted.ID
	workloadScaleHTTP(t, api.Config.Handler, http.MethodPost, operationPath+"/approval", reviewer, "", "",
		map[string]string{"decision": "approve"}, http.StatusOK)
	waitWorkloadScale(t, db, accepted.ID, "observing")
	expediteWorkloadScale(t, db, accepted.ID)
	waitWorkloadScale(t, db, accepted.ID, "succeeded")
	verifyConfirmedWorkloadScale(t, db, inventory.ClusterSnapshotQuery{Tenant: "tenant", Project: "project", Account: cluster.vendor,
		Region: cluster.region, ID: cluster.id, Limit: 1}, actor, accepted.ID, snapshot)
	pitrExec(t, db, `UPDATE cmp_memberships SET role='viewer' WHERE (tenant_id,project_id,principal_id)=('tenant','project','operator')`)
	var confirmed operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, api.Config.Handler, http.MethodGet, operationPath, actor, "", "", nil, http.StatusOK), &confirmed)
	return confirmed
}

func verifyWorkloadIsolationRelease(t *testing.T, api *httptest.Server, token string, op operations.Operation, from, until time.Time,
	archive workloadIsolationReleaseFixture, recoverySnapshot, currentSnapshot, issue string,
) {
	t.Helper()
	args, signed := operationReleaseFixture(t, api.URL, op.Account, op, from, until, operationReleaseFixtureOptions{WorkloadIsolation: &archive})
	var output bytes.Buffer
	err := commands.RunOperationsClient(t.Context(), args, api.URL, token, bytes.NewReader(signed), &output, api.Client().Transport)
	var report struct {
		Passed bool `json:"passed"`
		Cases  []struct {
			Isolation *struct {
				Passed bool   `json:"passed"`
				Issue  string `json:"issue"`
				Proof  *struct {
					AffectedSnapshot  string   `json:"affected_snapshot"`
					Issues            []string `json:"issues"`
					RecoveredSnapshot struct {
						ID string `json:"id"`
					} `json:"recovered_snapshot"`
				} `json:"proof"`
			} `json:"workload_isolation"`
		} `json:"cases"`
	}
	pass := issue == ""
	if decodeErr := json.Unmarshal(output.Bytes(), &report); decodeErr != nil || (err == nil) != pass || report.Passed != pass ||
		len(report.Cases) != 1 || report.Cases[0].Isolation == nil {
		t.Fatalf("release gate wanted issue %q: %s %v", issue, output.String(), err)
	}
	proof := report.Cases[0].Isolation
	if proof.Passed != pass || proof.Proof == nil || proof.Proof.RecoveredSnapshot.ID != recoverySnapshot ||
		proof.Proof.AffectedSnapshot != currentSnapshot ||
		(!pass && (proof.Issue != "workload_isolation_threshold_not_met" || !slices.Contains(proof.Proof.Issues, issue))) {
		t.Fatalf("release gate returned incorrect isolation proof: %s", output.String())
	}
}
