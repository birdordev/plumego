package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/operations"
)

type siteOperationBudgetFixture struct {
	siteWriteFixture
	operation string
	requests  func() int32
	writes    func() int
}

func TestAcceptanceKubernetesSiteWorkerReadBudget(t *testing.T) {
	for _, action := range []string{"scale-workload", "restart-workload", "set-node-scheduling", "drain-node"} {
		t.Run(action, func(t *testing.T) {
			fixture := prepareBudgetedSiteOperation(t, action)
			checkKubernetesSiteWorkerBudget(t, fixture, action == "drain-node")
		})
	}
}

func prepareBudgetedSiteOperation(t *testing.T, action string) siteOperationBudgetFixture {
	t.Helper()
	if action == "set-node-scheduling" {
		fixture := &siteNodeSchedulingFixture{}
		site := prepareSiteNodeScheduler(t, fixture)
		input := operations.NodeSchedulingInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
			Snapshot: site.snapshot, UID: "server-uid", Name: "server-z", Unschedulable: new(true)}
		id := submitBudgetedSiteOperation(t, site, action, siteNodeSchedulingPath, input)
		return siteOperationBudgetFixture{site, id, fixture.requests.Load, func() int {
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			return fixture.writes
		}}
	}
	if action == "drain-node" {
		fixture := &nodeDrainOperationFixture{inventory: siteNodeSchedulingFixture{unschedulable: true}}
		site, _ := prepareNodeDrainOperation(t, fixture)
		id := submitBudgetedSiteOperation(t, site, action, siteDrainPath, nodeDrainSubmitInput(t, site, fixture))
		return siteOperationBudgetFixture{site, id, fixture.requests.Load, func() int {
			fixture.mu.Lock()
			defer fixture.mu.Unlock()
			return fixture.attemptA + fixture.attemptB
		}}
	}
	return prepareBudgetedSiteWorkload(t, action)
}

func prepareBudgetedSiteWorkload(t *testing.T, action string) siteOperationBudgetFixture {
	t.Helper()
	scale, restart := &scaleFixture{}, &restartFixture{kind: "Deployment", resource: "deployments", generation: 7, ready: true}
	verb := "scale"
	serve := scale.serve
	writes := func() int { return int(scale.writes.Load()) }
	collector := &workloadFixture{}
	if action == "restart-workload" {
		verb, serve = "restart", restart.serve
		collector.alternateBearer = restartWriterBearer
		writes = func() int {
			restart.mu.Lock()
			defer restart.mu.Unlock()
			return restart.patchCalls
		}
	}
	var requests atomic.Int32
	collector.mutation = func(w http.ResponseWriter, r *http.Request) bool {
		requests.Add(1)
		return serve(t, w, r)
	}
	site := prepareSiteWorkloadWriter(t, collector, verb)
	var input any = operations.WorkloadScaleInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
		Snapshot: site.snapshot, WorkloadScaleTarget: siteWorkloadTarget(), Replicas: new(4)}
	if action == "restart-workload" {
		input = operations.WorkloadRestartInput{Account: localKubeAccount, Region: localKubeSite, AssetID: "anchor-uid",
			Snapshot: site.snapshot, WorkloadScaleTarget: siteWorkloadTarget()}
	}
	id := submitBudgetedSiteOperation(t, site, action, projectBudgetRoot+"/kubernetes-workloads/"+verb, input)
	return siteOperationBudgetFixture{site, id, requests.Load, writes}
}

func submitBudgetedSiteOperation(t *testing.T, site siteWriteFixture, action, path string, input any) string {
	t.Helper()
	scheduleResponse(t, site.api, http.MethodPut, siteRolloutPath, summaryAdmin, `"0"`,
		`{"rules":[{"region":"dev-local","action":"`+action+`"}]}`, http.StatusOK)
	op := submitSiteWorkloadOperation(t, site.api, path, "site-worker-budget", site.version, input, http.StatusAccepted)
	approveSiteWorkload(t, site.api, op.ID, siteReviewerToken, http.StatusOK)
	return op.ID
}

func checkKubernetesSiteWorkerBudget(t *testing.T, fixture siteOperationBudgetFixture, drain bool) {
	t.Helper()
	var due time.Time
	err := fixture.db.QueryRowContext(t.Context(), `WITH deadline AS MATERIALIZED (SELECT clock_timestamp()+interval '5 minutes' AS next_at)
		INSERT INTO cmp_cloud_read_budgets (provider,remote_identity,api_class,min_interval_ms,next_at)
		SELECT 'kubernetes-site','kubernetes-site:anchor-uid:dev-local',kind,1,next_at
		FROM deadline CROSS JOIN (VALUES ('identity'),('control-read')) AS classes(kind) RETURNING next_at`).Scan(&due)
	if err != nil {
		t.Fatal(err)
	}
	before := fixture.requests()
	stop := startWorkloadScaleWorker(t, fixture.db, fixture.manifest)
	defer stop()
	waitKubernetesSiteReadDeferral(t, fixture.db, fixture.operation, "queued", 0, due)
	if fixture.requests() != before {
		t.Fatal("worker reached the site without its shared read allowance")
	}

	pitrExec(t, fixture.db, `CREATE FUNCTION fixture_block_kubernetes_final_reads() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
	    UPDATE cmp_cloud_read_budgets SET next_at=clock_timestamp()+interval '5 minutes'
	    WHERE provider='kubernetes-site';
	    RETURN NEW;
	END $$;
	CREATE TRIGGER fixture_block_kubernetes_final_reads AFTER UPDATE OF status ON cmp_instance_operations
	FOR EACH ROW WHEN (NEW.status='applying') EXECUTE FUNCTION fixture_block_kubernetes_final_reads();
	UPDATE cmp_cloud_read_budgets SET next_at='-infinity' WHERE provider='kubernetes-site'`)
	expediteWorkloadScale(t, fixture.db, fixture.operation)
	status, reason := "failed", "dispatch_unavailable"
	if drain {
		status, reason = "needs_review", "node_drain_dispatch_blocked"
	}
	if got := waitWorkloadScale(t, fixture.db, fixture.operation, status); got != reason || fixture.writes() != 0 {
		t.Fatalf("late deferral settled as %q with %d remote writes; want %q with zero writes", got, fixture.writes(), reason)
	}
	if drain {
		waitNodeDrainStep(t, fixture.db, fixture.operation, 1, "pending", 0)
	}
}

func waitKubernetesSiteReadDeferral(t *testing.T, db *sql.DB, id, status string, attempts int, due time.Time) {
	t.Helper()
	pitrWait(t, "Kubernetes worker read deferral", func(ctx context.Context) (bool, error) {
		var deferred bool
		err := db.QueryRowContext(ctx, `SELECT o.status=$2 AND t.status='queued' AND t.lease_owner IS NULL AND t.attempts=$3
			AND t.available_at=$4 AND q.state='deferred'
			FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
			JOIN cmp_operation_queue_snapshot AS q USING (operation_id) WHERE o.operation_id=$1`, id, status, attempts, due).Scan(&deferred)
		return deferred, err
	})
}
