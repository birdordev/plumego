package cloudtest

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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

func TestAcceptancePublicCloudWorkloadRestart(t *testing.T) {
	for _, cluster := range publicCloudClusterFixtures() {
		t.Run(cluster.command, func(t *testing.T) {
			t.Parallel()
			testPublicCloudWorkloadRestart(t, cluster)
		})
	}
}

func testPublicCloudWorkloadRestart(t *testing.T, cluster *clusterFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	const actor, reviewer = "fixture-workload-restart-operator-token", "fixture-workload-restart-reviewer-token"
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: cluster.vendor, region: cluster.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, cluster.remoteIdentity(), actor, reviewer)
	f := &restartFixture{kind: "Deployment", resource: "deployments", generation: 7, ready: true}
	if cluster.vendor == provider.AlibabaECS {
		f.kind, f.resource = "StatefulSet", "statefulsets"
	}
	collector := &workloadFixture{alternateBearer: restartWriterBearer, mutation: func(w http.ResponseWriter, r *http.Request) bool {
		return f.serve(t, w, r)
	}}
	scan, refresh, profile, readerPath, credentials := prepareWorkloadFixture(t, db, cluster, collector)
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(readerPath)
	writerPath := filepath.Join(dir, "restart-writer.json")
	workerPath := filepath.Join(dir, "worker.json")
	credentials.Token = restartWriterBearer
	saveWorkloadProfile(t, writerPath, credentials)
	saveWorkloadProfile(t, workerPath, map[string]string{workloadRef: profile})
	worker := startWorkloadScaleWorker(t, db, workerPath)
	defer func() {
		if worker != nil {
			worker()
		}
	}()
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	query := inventory.ClusterSnapshotQuery{Tenant: "tenant", Project: "project", Account: cluster.vendor, Region: cluster.region, ID: cluster.id, Limit: 1}
	snapshot, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, query)
	if err != nil || len(snapshot.Workloads) != 1 || snapshot.Workloads[0].Generation != 7 {
		t.Fatalf("Kubernetes generation missing in inventory: %+v %v", snapshot, err)
	}
	const project = "/v1/tenants/tenant/projects/project"
	const path = project + "/kubernetes-workloads/restart"
	const operationPath = project + "/operations/"
	input := operations.WorkloadRestartInput{Account: cluster.vendor, Region: cluster.region, AssetID: cluster.id, Snapshot: snapshot.Snapshot,
		WorkloadScaleTarget: provider.WorkloadScaleTarget{UID: "uid-billing", Namespace: "allowed", Kind: f.kind, Name: "billing"}}
	submit := func(key string) string {
		t.Helper()
		var op operations.Operation
		testsupport.DecodeProjectData(t, workloadScaleHTTP(t, api, http.MethodPost, path, actor, key, `"1"`, input, http.StatusAccepted), &op)
		if op.Status != "awaiting_approval" {
			t.Fatalf("restart bypassed independent approval: %+v", op)
		}
		return op.ID
	}
	approve := func(id, token string, status int) {
		t.Helper()
		workloadScaleHTTP(t, api, http.MethodPost, operationPath+id+"/approval", token, "", "", operations.Approval{Decision: "approve"}, status)
	}
	check := func(id, status, reason string, writes int) {
		t.Helper()
		if got := waitWorkloadScale(t, db, id, status); got != reason {
			t.Fatalf("expected %q, got %q", reason, got)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.patchCalls != writes {
			t.Fatalf("expected %d patches, got %d", writes, f.patchCalls)
		}
	}
	stale := input
	stale.Snapshot = "00000000-0000-4000-8000-000000000000"
	workloadScaleHTTP(t, api, http.MethodPost, path, actor, "stale-generation", `"1"`, stale, http.StatusPreconditionFailed)
	workloadScaleHTTP(t, api, http.MethodPost, strings.Replace(path, "/project/", "/other/", 1), actor, "other", `"1"`, input, http.StatusForbidden)
	if spec := workloadScaleHTTP(t, api, http.MethodGet, "/openapi.json", actor, "", "", nil, http.StatusOK); !strings.Contains(spec.Body.String(), "restartKubernetesWorkload") {
		t.Fatal("missing restart contract")
	}
	id := submit("restart-disabled")
	approve(id, actor, http.StatusForbidden)
	approve(id, reviewer, http.StatusOK)
	check(id, "failed", "dispatch_unavailable", 0)

	scope := cluster.region + "/" + cluster.id
	saveWorkloadProfile(t, profile, cloud.PublicCloudProfile{Ref: workloadRef, KubernetesWorkloads: map[string]string{scope: readerPath},
		KubernetesRestartWriters: map[string]string{scope: writerPath}})
	id = submit("restart-revoked")
	revoke := func() {
		if _, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET active=false
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','reviewer')`); err != nil {
			t.Error(err)
		}
	}
	f.nextRead.Store(&revoke)
	approve(id, reviewer, http.StatusOK)
	check(id, "failed", "dispatch_unavailable", 0)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET active=true
		WHERE (tenant_id,project_id,principal_id)=('tenant','project','reviewer')`); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.paused = true
	f.mu.Unlock()
	id = submit("restart-unsafe-strategy")
	approve(id, reviewer, http.StatusOK)
	check(id, "failed", "workload_restart_preconditions_unconfirmed", 0)
	f.mu.Lock()
	f.paused, f.conflict = false, true
	f.mu.Unlock()
	id = submit("restart-conflict")
	approve(id, reviewer, http.StatusOK)
	check(id, "failed", "workload_restart_rejected", 1)
	f.mu.Lock()
	f.conflict, f.throttlePatch = false, true
	f.mu.Unlock()
	id = submit("restart-lost-response")
	verifyRestartCLIReplay(t, api, actor, id, input)
	approve(id, reviewer, http.StatusOK)
	check(id, "observing", "submission_outcome_unknown", 2)
	assertWorkloadCooldown(t, db, id, "observing", 0)
	worker()
	worker = startWorkloadScaleWorker(t, db, workerPath)
	assertWorkloadCooldown(t, db, id, "observing", 0)
	verifyRestartTask(t, db, id)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET max_attempts=attempts+1 WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	releaseWorkloadCooldown(t, db, id)
	check(id, "needs_review", "workload_restart_requires_evidence", 2)
	f.mu.Lock()
	f.ready = true
	f.mu.Unlock()
	saveWorkloadProfile(t, profile, cloud.PublicCloudProfile{Ref: workloadRef, KubernetesWorkloads: map[string]string{scope: readerPath}})
	workloadScaleHTTP(t, api, http.MethodPost, operationPath+id+"/retry-observation", reviewer, "", "",
		map[string]string{"evidence_ref": "kubernetes/restart-recovery"}, http.StatusOK)
	check(id, "succeeded", "workload_restart_converged", 2)
	var detail operations.Operation
	testsupport.DecodeProjectData(t, workloadScaleHTTP(t, api, http.MethodGet, operationPath+id, actor, "", "", nil, http.StatusOK), &detail)
	if detail.WorkloadRestartIntent == nil || detail.WorkloadRestartIntent.Generation != 7 ||
		detail.WorkloadRestartIntent.Snapshot != snapshot.Snapshot || detail.WorkloadRestartIntent.Replicas != 1 {
		t.Fatalf("restart admission evidence lost: %+v", detail)
	}
	verifyRestartEvidence(t, db, f, detail, workerPath, actor)
	check(id, "succeeded", "workload_restart_converged", 2)
	next, err := inventory.NewStore(db).ReadClusterWorkloads(ctx, actor, query)
	if err != nil || len(next.Workloads) != 1 || next.Snapshot == snapshot.Snapshot || next.Workloads[0].Generation != 8 ||
		next.Workloads[0].Ready == nil || *next.Workloads[0].Ready != 1 {
		t.Fatalf("converged generation not published: %+v %v", next, err)
	}
	worker()
	worker = nil
	input.Snapshot = next.Snapshot
	id = submit("restart-canceled")
	approve(id, reviewer, http.StatusOK)
	workloadScaleHTTP(t, api, http.MethodPost, project+"/kubernetes-workloads/scale", actor, "scale-while-restart", `"1"`,
		operations.WorkloadScaleInput{Account: input.Account, Region: input.Region, AssetID: input.AssetID, Snapshot: input.Snapshot,
			WorkloadScaleTarget: input.WorkloadScaleTarget, Replicas: new(2)}, http.StatusConflict)
	workloadScaleHTTP(t, api, http.MethodPost, operationPath+id+"/cancellation", actor, "", "", struct{}{}, http.StatusOK)
	check(id, "failed", "canceled_before_dispatch", 2)
}

func verifyRestartCLIReplay(t *testing.T, handler http.Handler, token, id string, input operations.WorkloadRestartInput) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	var output bytes.Buffer
	args := []string{"restart-workload", "tenant", "project", "--idempotency-key", "restart-lost-response", "--if-match", "1"}
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, token, workloadScaleBody(t, input), &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), id) {
		t.Fatalf("CLI could not replay restart request: %v", err)
	}
}

func verifyRestartTask(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var topic string
	var lease, ready bool
	if err := db.QueryRowContext(t.Context(), `SELECT t.topic,t.first_lease_at IS NOT NULL,q.state='deferred'
		FROM cmp_operation_tasks AS t JOIN cmp_operation_queue_snapshot AS q ON q.operation_id=t.id WHERE t.id=$1`, id).
		Scan(&topic, &lease, &ready); err != nil || topic != "cmp.kubernetes.workload-restart.v1" || !lease || !ready {
		t.Fatalf("restart absent from queue evidence: %s %t %t %v", topic, lease, ready, err)
	}
}
