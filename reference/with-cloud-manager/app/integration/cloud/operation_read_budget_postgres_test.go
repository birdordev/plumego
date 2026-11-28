package cloudtest

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePriorityCloudOperationReadBudget(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
				t.Fatal(err)
			}
			fixture := target.fixture()
			seedPowerDrillData(t, db, fixture, target.parked)
			pitrExec(t, db, `INSERT INTO cmp_operation_read_budgets
				(provider,tenant_id,account_id,region,api_class,action,min_interval_ms,next_at)
				SELECT $1,'tenant',$1,$2,api_class,'start',60000,clock_timestamp()+interval '5 minutes'
				FROM unnest(ARRAY['identity','preflight','observation']) AS api_class`, target.provider, fixture.region)
			accepted := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "metered-start")
			pitrExec(t, db, "UPDATE cmp_operation_tasks SET max_attempts=1 WHERE id=$1", accepted.ID)

			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				fixture.serve(t, w, r)
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := cloudFixtureTransport{endpoint, server.Client().Transport}
			profile := pitrWorkerProfile(t, fixture)
			verifyInventoryDefersOperationIdentity(t, db, target.provider, fixture.region, accepted.ID, profile, transport, &requests)
			waitDeferred := func(class, status string, attempts int) {
				t.Helper()
				pitrWait(t, class+" read budget deferral", func(ctx context.Context) (bool, error) {
					var ok bool
					err := db.QueryRowContext(ctx, `SELECT o.status=$3 AND t.status='queued' AND t.lease_owner IS NULL
						AND t.attempts=$4 AND t.available_at=b.next_at AND q.state='deferred'
						AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events
						    WHERE operation_id=o.operation_id AND status IN ('failed','needs_review'))
						FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
						JOIN cmp_operation_queue_snapshot AS q USING (operation_id)
						JOIN cmp_operation_read_budgets AS b ON (b.tenant_id,b.account_id,b.region,b.action)=(o.tenant_id,o.account_id,o.region,o.action)
						WHERE o.operation_id=$1 AND b.api_class=$2`, accepted.ID, class, status, attempts).Scan(&ok)
					return ok, err
				})
			}
			makeDue := func(class string) {
				t.Helper()
				pitrExec(t, db, "UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE api_class IN ('identity',$1)", class)
				pitrExec(t, db, "UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1 AND status='queued'", accepted.ID)
			}

			stop := startReadBudgetWorker(t, db, "dispatch", profile, transport)
			defer stop()
			waitDeferred("identity", "queued", 0)
			if requests.Load() != 0 {
				t.Fatal("a request bypassed the identity budget")
			}
			makeDue("identity")
			waitDeferred("preflight", "queued", 0)
			if requests.Load() != 1 || fixture.reads.Load() != 0 || fixture.writes.Load() != 0 {
				t.Fatal("preflight admission allowed an unbudgeted request")
			}
			makeDue("preflight")
			pitrWait(t, "persisted dispatch", func(ctx context.Context) (bool, error) {
				var ok bool
				err := db.QueryRowContext(ctx, `SELECT o.status='observing' AND t.status='queued' AND t.attempts=1
					AND EXISTS (SELECT 1 FROM cmp_operation_read_budgets WHERE api_class='preflight' AND isfinite(next_at))
					FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
					WHERE o.operation_id=$1`, accepted.ID).Scan(&ok)
				return ok, err
			})
			stop()
			if fixture.writes.Load() != 1 {
				t.Fatal("read budget interfered with the already authorized mutation")
			}
			readsBefore := fixture.reads.Load()
			var receipt string
			if err := db.QueryRowContext(t.Context(), "SELECT COALESCE(provider_request_id,'') FROM cmp_instance_operations WHERE operation_id=$1", accepted.ID).Scan(&receipt); err != nil {
				t.Fatal(err)
			}

			makeDue("identity")
			observer := startReadBudgetWorker(t, db, "observe-only", profile, transport)
			defer observer()
			waitDeferred("observation", "observing", 1)
			var deferredReceipt string
			if err := db.QueryRowContext(t.Context(), "SELECT COALESCE(provider_request_id,'') FROM cmp_instance_operations WHERE operation_id=$1", accepted.ID).
				Scan(&deferredReceipt); err != nil || deferredReceipt != receipt || fixture.reads.Load() != readsBefore {
				t.Fatalf("deferral changed dispatch evidence or sent a read: %v", err)
			}
			makeDue("observation")
			waitPITRDone(t, db, accepted.ID)
			var complete bool
			if err := db.QueryRowContext(t.Context(), `SELECT status='succeeded'
				AND EXISTS (SELECT 1 FROM cmp_operation_read_budgets WHERE api_class='observation' AND isfinite(next_at))
				FROM cmp_instance_operations WHERE operation_id=$1`, accepted.ID).Scan(&complete); err != nil || !complete || fixture.writes.Load() != 1 {
				t.Fatalf("read-only worker failed to reconcile the original dispatch: %t %v", complete, err)
			}
		})
	}
}

func verifyInventoryDefersOperationIdentity(t *testing.T, db *sql.DB, providerName, region, operationID, profile string,
	transport http.RoundTripper, requests *atomic.Int32,
) {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_cloud_read_budgets(provider,remote_identity,api_class,min_interval_ms)
		SELECT provider,remote_identity,'identity',60000 FROM cmp_cloud_accounts WHERE (tenant_id,account_id)=('tenant',$1)`, providerName)
	pitrExec(t, db, `INSERT INTO cmp_inventory_read_budgets(provider,api_class,min_interval_ms,next_at)
		VALUES ($1,'inventory',60000,clock_timestamp()+interval '5 minutes')`, providerName)
	pitrExec(t, db, `INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,interval_seconds,next_at)
		VALUES ('tenant',$1,$2,'instance',300,clock_timestamp())`, providerName, region)
	stopScan, waitScan := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{"fixture/pitr": profile}, transport))
	pitrWait(t, "inventory consuming a shared identity slot before local inventory deferral", func(ctx context.Context) (bool, error) {
		var deferred bool
		err := db.QueryRowContext(ctx, `SELECT s.lease_until IS NULL AND s.next_at=b.next_at AND isfinite(c.next_at)
			FROM cmp_inventory_schedules AS s CROSS JOIN cmp_inventory_read_budgets AS b CROSS JOIN cmp_cloud_read_budgets AS c`).Scan(&deferred)
		return deferred, err
	})
	stopScan()
	waitScan()
	if got := requests.Load(); got != 1 {
		t.Fatalf("expected exactly one provider identity request from inventory, got %d", got)
	}
	pitrExec(t, db, "UPDATE cmp_operation_read_budgets SET next_at='-infinity' WHERE api_class='identity'")
	stopWorker := startReadBudgetWorker(t, db, "dispatch", profile, transport)
	pitrWait(t, "operation deferral by the inventory identity request", func(ctx context.Context) (bool, error) {
		var deferred bool
		err := db.QueryRowContext(ctx, `SELECT t.available_at=c.next_at AND t.status='queued' AND t.attempts=0
			AND t.lease_owner IS NULL AND NOT isfinite(b.next_at)
			FROM cmp_operation_tasks AS t CROSS JOIN cmp_cloud_read_budgets AS c CROSS JOIN cmp_operation_read_budgets AS b
			WHERE t.id=$1 AND b.api_class='identity'`, operationID).Scan(&deferred)
		return deferred, err
	})
	stopWorker()
	if got := requests.Swap(0); got != 1 {
		t.Fatalf("worker sent a provider request despite shared identity deferral: total=%d", got)
	}
	pitrExec(t, db, "DELETE FROM cmp_cloud_read_budgets")
	pitrExec(t, db, `UPDATE cmp_operation_read_budgets SET next_at=clock_timestamp()+interval '5 minutes' WHERE api_class='identity'`)
	pitrExec(t, db, "UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1", operationID)
}

func startReadBudgetWorker(t *testing.T, db *sql.DB, mode, profile string, transport http.RoundTripper) func() {
	t.Helper()
	store, err := cloud.ConfiguredOperationWorkerStore(db, cloud.WorkerConfig{Mode: mode, Pool: "short"})
	if err != nil {
		t.Fatal(err)
	}
	store = store.WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, check func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return cloud.ConnectPublicCloudOperatorWithReadBudget(ctx, binding, profile, transport, check)
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return nil, errors.New("unbudgeted connector used by priority cloud")
		})
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(8 * time.Second):
			t.Error("budgeted worker did not stop")
		}
	})
	t.Cleanup(stop)
	return stop
}
