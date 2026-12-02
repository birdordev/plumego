package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePublicCloudWorkloadScale(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadScale(t, cluster)
		})
	}
}

func testPublicCloudWorkloadScale(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-workload-scale-operator-token", "fixture-workload-scale-reviewer-token"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_memberships SET role='admin' WHERE principal_id='operator'"); err != nil {
		t.Fatal(err)
	}
	kube := &scaleFixture{}
	convergence := &convergenceFixture{scale: kube}
	var nextScaleRead atomic.Pointer[func()]
	collector := &workloadFixture{mutation: func(w http.ResponseWriter, r *http.Request) bool {
		if convergence.serve(t, w, r) {
			return true
		}
		handled := kube.serve(t, w, r)
		if handled && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/scale") {
			if hook := nextScaleRead.Swap(nil); hook != nil {
				(*hook)()
			}
		}
		return handled
	}}
	scan, refresh, profilePath, readerPath, credentials := prepareWorkloadFixture(t, db, cluster, collector)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	writerPath := filepath.Join(t.TempDir(), "writer.json")
	credentials.Token = scaleFixtureBearer
	saveWorkloadProfile(t, writerPath, cloud.WorkloadScaleProfile{ClusterWorkloadProfile: credentials, MaxReplicas: 8})
	manifest := filepath.Join(t.TempDir(), "worker.json")
	saveWorkloadProfile(t, manifest, map[string]string{workloadRef: profilePath})
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	cancel := startWorkloadScaleWorker(t, workerDB, manifest)
	defer cancel()

	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := inventory.ClusterSnapshotQuery{Tenant: "tenant", Project: "project", Account: cluster.vendor,
		Region: cluster.region, ID: cluster.id, Limit: 1}
	snapshot, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, scope)
	if err != nil {
		t.Fatal(err)
	}
	const root = "/v1/tenants/tenant/projects/"
	const operationsPath = root + "project/operations/"
	path := root + "project/kubernetes-workloads/scale"
	input := operations.WorkloadScaleInput{Account: cluster.vendor, Region: cluster.region, AssetID: cluster.id, Snapshot: snapshot.Snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: "Deployment", Name: "billing"}, Replicas: new(4)}
	submit := func(key string) operations.Operation {
		var op operations.Operation
		receipt := workloadScaleHTTP(t, app, http.MethodPost, path, actor, key, `"1"`, input, http.StatusAccepted)
		testsupport.DecodeProjectData(t, receipt, &op)
		if op.Status != "awaiting_approval" || receipt.Header().Get("Location") != operationsPath+op.ID {
			t.Fatalf("invalid workload approval receipt: %+v", op)
		}
		return op
	}
	approve := func(id string) {
		workloadScaleHTTP(t, app, http.MethodPost, operationsPath+id+"/approval", reviewer, "", "",
			map[string]string{"decision": "approve"}, http.StatusOK)
	}

	bad := input
	bad.Snapshot = "00000000-0000-4000-8000-000000000000"
	workloadScaleHTTP(t, app, http.MethodPost, path, actor, "stale", `"1"`, bad, http.StatusPreconditionFailed)
	workloadScaleHTTP(t, app, http.MethodPost, root+"other/kubernetes-workloads/scale", actor, "other", `"1"`, input, http.StatusForbidden)
	workloadScaleHTTP(t, app, http.MethodPost, path, actor, "revision", `"9"`, input, http.StatusPreconditionFailed)
	bad = input
	bad.Replicas = nil
	workloadScaleHTTP(t, app, http.MethodPost, path, actor, "zero", `"1"`, bad, http.StatusBadRequest)

	if r := workloadScaleHTTP(t, app, http.MethodGet, "/openapi.json", actor, "", "", nil, http.StatusOK); !strings.Contains(r.Body.String(), "scaleKubernetesWorkload") {
		t.Fatal("scale contract missing from OpenAPI")
	}
	op := submit("disabled")
	var admitted operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, app, http.MethodGet, operationsPath+op.ID, actor, "", "", nil, http.StatusOK), &admitted)
	wantAdmission := operations.WorkloadScaleAdmission{Snapshot: input.Snapshot, KubernetesVersion: "1.30.4",
		CredentialRevision: 1, OwnershipRevision: 1}
	if admitted.WorkloadScaleAdmission == nil || *admitted.WorkloadScaleAdmission != wantAdmission ||
		admitted.WorkloadScaleIntent == nil || admitted.WorkloadScaleIntent.UID != input.UID {
		t.Fatalf("operation detail did not retain its submission evidence: %+v", admitted)
	}
	httpAPI := httptest.NewTLSServer(app)
	defer httpAPI.Close()
	var receipt bytes.Buffer
	args := []string{"scale-workload", "tenant", "project", "--idempotency-key", "disabled", "--if-match", "1"}
	if err := commands.RunOperationsClient(ctx, args, httpAPI.URL, actor, workloadScaleBody(t, input), &receipt, httpAPI.Client().Transport); err != nil ||
		!strings.Contains(receipt.String(), op.ID) {
		t.Fatalf("CLI did not replay same scale intent: %v", err)
	}
	approve(op.ID)
	waitWorkloadScale(t, db, op.ID, "failed")
	if _, err := db.ExecContext(ctx, `UPDATE cmp_workload_scale_intents SET admission_snapshot_id=NULL,admission_cluster_version=NULL
		WHERE operation_id=$1`, op.ID); err != nil {
		t.Fatal(err)
	}
	var legacy operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, app, http.MethodGet, operationsPath+op.ID, actor, "", "", nil, http.StatusOK), &legacy)
	if legacy.WorkloadScaleAdmission != nil || legacy.WorkloadScaleIntent == nil || *legacy.WorkloadScaleIntent != *admitted.WorkloadScaleIntent {
		t.Fatalf("existing scale operation could not read its original intent: %+v", legacy)
	}
	if kube.writes.Load() != 0 {
		t.Fatal("missing writer config allowed a scale")
	}
	profile := cloud.PublicCloudProfile{Ref: workloadRef,
		KubernetesWorkloads:       map[string]string{cluster.region + "/" + cluster.id: readerPath},
		KubernetesWorkloadWriters: map[string]string{cluster.region + "/" + cluster.id: writerPath}}
	saveWorkloadProfile(t, profilePath, profile)
	readOnlyProfile := profile
	readOnlyProfile.KubernetesWorkloadWriters = nil

	kube.mode.Store(scaleFixtureThrottled)
	limited := submit("scale-preflight-throttled")
	approve(limited.ID)
	assertWorkloadCooldown(t, db, limited.ID, "queued", 0)
	assertWorkloadCooldownScope(t, db, limited.ID)
	if kube.writes.Load() != 0 {
		t.Fatal("the operation dispatched while its preflight was throttled")
	}
	workloadScaleHTTP(t, app, http.MethodPost, operationsPath+limited.ID+"/cancellation", actor, "", "", struct{}{}, http.StatusOK)

	kube.denyScaleRead.Store(true)
	kube.mode.Store(scaleFixtureReady)
	op = submit("readback-unauthorized")
	approve(op.ID)
	assertWorkloadCooldown(t, db, op.ID, "queued", 0)
	releaseWorkloadCooldown(t, db, op.ID)
	assertWorkloadScalePreflightRejected(t, db, kube, op.ID, "workload_scale_preflight_unavailable")
	if kube.autoscalerLists.Load() != 0 {
		t.Fatal("reader permission failure reached the writer preflight")
	}
	kube.denyScaleRead.Store(false)

	kube.mode.Store(scaleFixtureWrongUID)
	op = submit("wrong-uid")
	approve(op.ID)
	waitWorkloadScale(t, db, op.ID, "failed")
	if kube.writes.Load() != 0 {
		t.Fatal("replacement workload was sent a write")
	}
	kube.mode.Store(scaleFixtureReady)
	op = submit("hpa-after-approval")
	addAutoscaler := func() { kube.mode.Store(scaleFixtureHPATarget) }
	nextScaleRead.Store(&addAutoscaler)
	approve(op.ID)
	assertWorkloadScalePreflightRejected(t, db, kube, op.ID, "workload_scale_managed_by_hpa")
	if kube.autoscalerLists.Load() != 2 {
		t.Fatalf("HPA preflight did not find the target on the second page: %d calls", kube.autoscalerLists.Load())
	}
	var blocked operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, app, http.MethodGet, operationsPath+op.ID, actor, "", "", nil, http.StatusOK), &blocked)
	if blocked.OutcomeReason != "workload_scale_managed_by_hpa" {
		t.Fatalf("operation API returned the wrong HPA outcome: %q", blocked.OutcomeReason)
	}
	receipt.Reset()
	if err := commands.RunOperationsClient(ctx, []string{"get", "tenant", "project", op.ID}, httpAPI.URL, actor, nil, &receipt, httpAPI.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var cliBlocked operations.Operation
	if err := json.Unmarshal(receipt.Bytes(), &cliBlocked); err != nil || cliBlocked.OutcomeReason != blocked.OutcomeReason {
		t.Fatalf("operation CLI did not expose its HPA outcome: %q %v", cliBlocked.OutcomeReason, err)
	}

	kube.mode.Store(scaleFixtureHPADenied)
	op = submit("hpa-list-forbidden")
	approve(op.ID)
	assertWorkloadScalePreflightRejected(t, db, kube, op.ID, "workload_scale_preflight_unavailable")

	kube.mode.Store(scaleFixtureConflict)
	op = submit("conflict")
	approve(op.ID)
	if reason := waitWorkloadScale(t, db, op.ID, "failed"); reason != "workload_scale_rejected" || kube.replicas.Load() != 0 {
		t.Fatalf("resourceVersion conflict was accepted: %s", reason)
	}

	kube.mode.Store(scaleFixtureLoseReceipt)
	key := inventory.Key{
		Tenant: scope.Tenant, Account: scope.Account, Region: scope.Region, Kind: provider.KubernetesCluster,
	}
	late, err := inventory.NewStore(db).PrepareClusterWorkloads(ctx, key, cluster.id, 1,
		func(context.Context) ([]provider.ClusterWorkload, error) {
			return slices.Clone(snapshot.Workloads), nil
		})
	if err != nil {
		t.Fatal(err)
	}
	op = submit("drop-receipt")
	if replay := submit("drop-receipt"); replay.ID != op.ID {
		t.Fatal("workload request was duplicated")
	}
	assertActiveWorkloadScale(t, db, app, op.ID, cluster, actor, input)
	approve(op.ID)
	waitWorkloadScale(t, db, op.ID, "observing")
	saveWorkloadProfile(t, profilePath, readOnlyProfile)
	preflightLists := kube.autoscalerLists.Load()
	kube.mode.Store(scaleFixtureThrottled)
	expediteWorkloadScale(t, db, op.ID)
	assertWorkloadCooldown(t, db, op.ID, "observing", 1)
	kube.mode.Store(scaleFixtureDrift)
	releaseWorkloadCooldown(t, db, op.ID)
	if reason := waitWorkloadScale(t, db, op.ID, "needs_review"); reason != "workload_scale_requires_evidence" {
		t.Fatalf("writer removal prevented read-only drift detection: %s", reason)
	}
	workloadScaleHTTP(t, app, http.MethodPost, operationsPath+op.ID+"/resolution", reviewer, "", "",
		map[string]string{"decision": "succeeded", "evidence_ref": "kubernetes/unverified"}, http.StatusConflict)
	kube.mode.Store(scaleFixtureReady)
	publishNewerSnapshot := func() {
		commit, err := inventory.NewStore(db).PrepareClusterWorkloads(ctx, key, cluster.id, 1,
			func(context.Context) ([]provider.ClusterWorkload, error) {
				return slices.Clone(snapshot.Workloads), nil
			})
		if err == nil {
			err = dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error { return commit(ctx, tx) })
		}
		if err != nil {
			t.Errorf("publish workload snapshot during scale readback: %v", err)
		}
	}
	nextScaleRead.Store(&publishNewerSnapshot)
	workloadScaleHTTP(t, app, http.MethodPost, operationsPath+op.ID+"/retry-observation", reviewer, "", "",
		map[string]string{"evidence_ref": "kubernetes/concurrent-snapshot"}, http.StatusOK)
	if reason := waitWorkloadScale(t, db, op.ID, "needs_review"); reason != "observation_unavailable" {
		t.Fatalf("conflicting newer snapshot returned %q", reason)
	}
	newer, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, scope)
	if err != nil || len(newer.Workloads) != 1 || newer.Workloads[0].Desired == nil ||
		*newer.Workloads[0].Desired != 0 || newer.Snapshot == snapshot.Snapshot {
		t.Fatalf("newer workload snapshot was not preserved: %+v %v", newer, err)
	}
	pitrExec(t, db, `CREATE SEQUENCE fixture_scale_confirmation_conflict;
		CREATE FUNCTION fixture_retry_scale_confirmation() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.outcome_reason='workload_scale_observed' AND NOT (SELECT is_called FROM fixture_scale_confirmation_conflict) THEN
				PERFORM nextval('fixture_scale_confirmation_conflict');
				RAISE EXCEPTION 'fixture scale confirmation serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_retry_scale_confirmation BEFORE UPDATE OF outcome_reason ON cmp_instance_operations
			FOR EACH ROW EXECUTE FUNCTION fixture_retry_scale_confirmation();`)
	loseConfirmationReply := func() { fault.armed.Store(true) }
	kube.mode.Store(scaleFixtureHPADenied)
	nextScaleRead.Store(&loseConfirmationReply)
	workloadScaleHTTP(t, app, http.MethodPost, operationsPath+op.ID+"/retry-observation", reviewer, "", "",
		map[string]string{"evidence_ref": "kubernetes/scale-readback"}, http.StatusOK)
	waitWorkloadScale(t, db, op.ID, "succeeded")
	if kube.writes.Load() != 2 {
		t.Fatalf("ambiguous submission was resent: %d writes", kube.writes.Load())
	}
	if kube.autoscalerLists.Load() != preflightLists {
		t.Fatal("read-only scale recovery re-ran the HPA write preflight")
	}
	var attempts int
	var generation int64
	var conflict bool
	if err := db.QueryRowContext(ctx, `SELECT t.attempts,asset.workload_change_generation,
		(SELECT is_called FROM fixture_scale_confirmation_conflict)
		FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
		JOIN cmp_inventory_objects AS asset ON (asset.scope_id,asset.external_id)=(o.scope_id,o.external_id)
		WHERE o.operation_id=$1`, op.ID).Scan(&attempts, &generation, &conflict); err != nil ||
		!conflict || !fault.replyLost.Load() || attempts != 1 || generation != 1 {
		t.Fatalf("scale confirmation recovery: conflict=%t lost_reply=%t attempts=%d generation=%d err=%v",
			conflict, fault.replyLost.Load(), attempts, generation, err)
	}
	verifyConfirmedWorkloadScale(t, db, scope, actor, op.ID, newer.Snapshot)
	assertWorkloadScaleRelease(t, db, httpAPI, app, cluster.vendor, actor, operationsPath+op.ID)
	if err := dbutil.WithTransaction(ctx, db, nil, func(tx *sql.Tx) error { return late(ctx, tx) }); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("older workload refresh overwrote confirmed scale: %v", err)
	}
	readReplicaSnapshot := func(want int) string {
		t.Helper()
		current, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, scope)
		if err != nil || len(current.Workloads) != 1 || current.Workloads[0].Desired == nil ||
			*current.Workloads[0].Desired != want {
			t.Fatalf("expected snapshot to contain %d replicas: %+v %v", want, current, err)
		}
		return current.Snapshot
	}
	input.Snapshot, input.Replicas = readReplicaSnapshot(4), new(0)
	kube.mode.Store(scaleFixtureReady)
	saveWorkloadProfile(t, profilePath, profile)
	disabledZero := submit("zero-disabled")
	approve(disabledZero.ID)
	if reason := waitWorkloadScale(t, db, disabledZero.ID, "failed"); reason != "workload_scale_zero_disabled" || kube.writes.Load() != 2 {
		t.Fatalf("default writer permitted zero replicas: %q %d writes", reason, kube.writes.Load())
	}
	saveWorkloadProfile(t, writerPath, cloud.WorkloadScaleProfile{ClusterWorkloadProfile: credentials, MaxReplicas: 8, AllowScaleToZero: true})
	kube.expectedReplicas.Store(new(int32(0)))
	kube.mode.Store(scaleFixtureLoseReceipt)
	zero := submit("zero-ambiguous-receipt")
	if replay := submit("zero-ambiguous-receipt"); replay.ID != zero.ID {
		t.Fatal("zero replica request was duplicated")
	}
	approve(zero.ID)
	waitWorkloadScale(t, db, zero.ID, "observing")
	saveWorkloadProfile(t, profilePath, readOnlyProfile)
	kube.mode.Store(scaleFixtureReady)
	expediteWorkloadScale(t, db, zero.ID)
	waitWorkloadScale(t, db, zero.ID, "succeeded")
	if kube.writes.Load() != 3 || kube.replicas.Load() != 0 {
		t.Fatalf("zero write was resent or not observed: %d writes, %d replicas", kube.writes.Load(), kube.replicas.Load())
	}
	assertWorkloadScaleRelease(t, db, httpAPI, app, cluster.vendor, actor, operationsPath+zero.ID)
	assertWorkloadConvergence(t, db, convergence, manifest, actor, reviewer, zero.ID, 0, int(convergenceTerminating), 1, 0, 1)

	input.Snapshot, input.Replicas = readReplicaSnapshot(0), new(4)
	kube.expectedReplicas.Store(nil)
	saveWorkloadProfile(t, writerPath, cloud.WorkloadScaleProfile{ClusterWorkloadProfile: credentials, MaxReplicas: 8})
	saveWorkloadProfile(t, profilePath, profile)
	resume := submit("resume-after-zero")
	approve(resume.ID)
	waitWorkloadScale(t, db, resume.ID, "observing")
	expediteWorkloadScale(t, db, resume.ID)
	waitWorkloadScale(t, db, resume.ID, "succeeded")
	readReplicaSnapshot(4)
	if kube.writes.Load() != 4 || kube.replicas.Load() != 4 {
		t.Fatalf("resume did not restore the original replica count: %d writes, %d replicas", kube.writes.Load(), kube.replicas.Load())
	}
	assertWorkloadConvergence(t, db, convergence, manifest, actor, reviewer, resume.ID, 4, int(convergenceUnready), 4, 3, 0)
	assertSupersededWorkloadConvergence(t, db, manifest, actor, op.ID)
}

func assertWorkloadScalePreflightRejected(t *testing.T, db *sql.DB, kube *scaleFixture, id, want string) {
	t.Helper()
	if reason := waitWorkloadScale(t, db, id, "failed"); reason != want || kube.writes.Load() != 0 {
		t.Fatalf("scale preflight reason=%q writes=%d, want %q and zero writes", reason, kube.writes.Load(), want)
	}
	var dispatched bool
	if err := db.QueryRowContext(t.Context(), `SELECT EXISTS(SELECT FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying')`, id).
		Scan(&dispatched); err != nil || dispatched {
		t.Fatalf("blocked scale dispatch was recorded: %t, %v", dispatched, err)
	}
}

func assertWorkloadScaleRelease(t *testing.T, db *sql.DB, server *httptest.Server, app http.Handler, vendor, actor, path string) {
	t.Helper()
	ctx := t.Context()
	var op operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, app, http.MethodGet, path, actor, "", "", nil, http.StatusOK), &op)
	if op.WorkloadScaleIntent == nil || op.OutcomeReason != "workload_scale_observed" {
		t.Fatalf("workload operation did not expose its verified readback: %+v", op)
	}
	var until time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&until); err != nil {
		t.Fatal(err)
	}
	verify := func(approved operations.Operation, issue string) {
		t.Helper()
		args, evidence := operationReleaseFixture(t, server.URL, vendor, approved, op.CreatedAt, until, operationReleaseFixtureOptions{})
		var output bytes.Buffer
		err := commands.RunOperationsClient(ctx, args, server.URL, actor, bytes.NewReader(evidence), &output, server.Client().Transport)
		var report struct {
			Passed bool `json:"passed"`
		}
		wantPass := issue == ""
		if json.Unmarshal(output.Bytes(), &report) != nil || (err == nil) != wantPass || report.Passed != wantPass ||
			(!wantPass && !strings.Contains(output.String(), issue)) {
			t.Fatalf("workload release wanted %q: %s %v", issue, output.String(), err)
		}
	}
	verify(op, "")
	intent := *op.WorkloadScaleIntent
	intent.UID = "another-approved-uid"
	op.WorkloadScaleIntent = &intent
	verify(op, "workload_scale_intent_mismatch")
}

func assertActiveWorkloadScale(t *testing.T, db *sql.DB, app http.Handler, id string, cluster *clusterFixture, actor string, input operations.WorkloadScaleInput) {
	t.Helper()
	const base = "/v1/tenants/tenant/projects/project/"
	workloadScaleHTTP(t, app, http.MethodPost, base+"operations/"+id+"/approval", actor, "", "",
		map[string]string{"decision": "approve"}, http.StatusForbidden)
	workloadScaleHTTP(t, app, http.MethodPost, base+"kubernetes-workloads/scale", actor, "second", `"1"`, input, http.StatusConflict)
	workloadScaleHTTP(t, app, http.MethodPatch, base+"assets/ownership", actor, "", `"1"`,
		inventory.OwnershipTransfer{Kind: provider.KubernetesCluster, Account: cluster.vendor, Region: cluster.region,
			AssetID: cluster.id, TargetProject: "other"}, http.StatusConflict)
	var active int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_workload_change_reservations WHERE operation_id=$1", id).Scan(&active); err != nil || active != 1 {
		t.Fatalf("missing operation reservation: %d %v", active, err)
	}
}

func verifyConfirmedWorkloadScale(t *testing.T, db *sql.DB, query inventory.ClusterSnapshotQuery, actor, id, oldSnapshot string) {
	t.Helper()
	ctx := t.Context()
	updated, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, query)
	if err != nil || len(updated.Workloads) != 1 || updated.Workloads[0].Desired == nil ||
		*updated.Workloads[0].Desired != 4 || updated.Snapshot == oldSnapshot || updated.Workloads[0].Ready != nil {
		t.Fatalf("confirmed scale snapshot not updated: %+v %v", updated, err)
	}
	var outbox, active int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM cmp_operation_event_outbox AS o JOIN cmp_instance_operation_events AS e ON o.sequence=e.event_id
			WHERE e.operation_id=$1 AND o.event_type='kubernetes-cluster.operation.succeeded'),
		(SELECT count(*) FROM cmp_workload_change_reservations WHERE operation_id=$1)`, id).Scan(&outbox, &active); err != nil || outbox != 1 || active != 0 {
		t.Fatalf("terminal evidence or reservation incorrect: outbox=%d active=%d error=%v", outbox, active, err)
	}
}

func startWorkloadScaleWorker(t *testing.T, db *sql.DB, manifest string) func() {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- cloud.RunWorker(ctx, db, cloud.WorkerConfig{Profiles: manifest, Pool: "long"}) }()
	return func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func expediteWorkloadScale(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1 AND status='queued'", id); err != nil {
		t.Fatal(err)
	}
}

func waitWorkloadScale(t *testing.T, db *sql.DB, id, want string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status, reason, queue string
		err := db.QueryRowContext(ctx, `SELECT o.status,COALESCE(o.outcome_reason,''),t.status FROM cmp_instance_operations o
			JOIN cmp_operation_tasks t ON o.operation_id=t.id WHERE o.operation_id=$1`, id).Scan(&status, &reason, &queue)
		if err != nil {
			t.Fatal(err)
		}
		terminal := want == "failed" || want == "needs_review" || want == "succeeded"
		if status == want && ((terminal && queue == "done") || (!terminal && queue == "queued")) {
			return reason
		}
		select {
		case <-ctx.Done():
			t.Fatalf("expected %s, got %s/%s (%s)", want, status, queue, reason)
		case <-ticker.C:
		}
	}
}
