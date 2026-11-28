package cloudtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePriorityCloudDispatchBudget(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			pitrExec(t, db, `INSERT INTO cmp_operation_dispatch_budgets(provider,tenant_id,account_id,region,action,min_interval_ms,next_at)
				VALUES ($1,'tenant',$1,$2,'start',120000,clock_timestamp()+interval '15 minutes')`, target.provider, fixture.region)
			accepted := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "scheduled-dispatch")
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fixture.serve(t, w, r)
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			worker := startPITRWorker(t, db, pitrWorkerProfile(t, fixture), "dispatch", cloudFixtureTransport{endpoint, server.Client().Transport})
			defer worker()
			pitrWait(t, "queue budget deferral", func(ctx context.Context) (bool, error) {
				var deferred bool
				err := db.QueryRowContext(ctx, `SELECT q.state='deferred' AND t.attempts=0 AND t.first_lease_at IS NULL
					FROM cmp_operation_queue_snapshot AS q JOIN cmp_operation_tasks AS t ON t.id=q.operation_id
					WHERE q.operation_id=$1`, accepted.ID).Scan(&deferred)
				return deferred, err
			})
			if got := fixture.writes.Load(); got != 0 {
				t.Fatalf("budget-blocked provider writes: %d", got)
			}
			pitrExec(t, db, "UPDATE cmp_operation_dispatch_budgets SET next_at='-infinity'")
			pitrExec(t, db, "UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1 AND status='queued'", accepted.ID)
			waitPITRDone(t, db, accepted.ID)
			var settled bool
			if err := db.QueryRowContext(t.Context(), `SELECT status='succeeded'
				AND EXISTS (SELECT 1 FROM cmp_operation_dispatch_budgets WHERE next_at>statement_timestamp()+interval '1 minute')
				AND NOT EXISTS (SELECT 1 FROM cmp_operation_account_cooldowns)
				FROM cmp_instance_operations WHERE operation_id=$1`, accepted.ID).Scan(&settled); err != nil || !settled {
				t.Fatalf("write budget or observation state was incorrect: %t %v", settled, err)
			}
			if got := fixture.writes.Load(); got != 1 {
				t.Fatalf("expected one signed provider mutation after deferral, got %d", got)
			}
		})
	}
}
