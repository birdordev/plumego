package cloudtest

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptancePriorityInstanceDispatchFence(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			for _, change := range []struct{ name, sql string }{
				{"credential-rotation", `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
					WHERE (tenant_id,account_id)=(NEW.tenant_id,NEW.account_id);`},
				{"recovery-freeze", `UPDATE cmp_operation_recovery_fence SET generation=generation+1,frozen=true,cutoff_at=clock_timestamp()
					WHERE singleton;`},
			} {
				t.Run(change.name, func(t *testing.T) { testPriorityInstanceDispatchFence(t, target, change.sql) })
			}
		})
	}
}

func testPriorityInstanceDispatchFence(t *testing.T, target rolloutPowerTarget, change string) {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	fixture := target.fixture()
	seedPowerDrillData(t, db, fixture, target.parked)
	op := submitPITRPower(t, pitrAPI(t, db), fixture, "start", "dispatch-fence")
	invalidateFixtureDispatch(t, db, change)

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	stop := startReadBudgetWorker(t, db, "dispatch", pitrWorkerProfile(t, fixture), cloudFixtureTransport{endpoint, server.Client().Transport})
	defer stop()
	assertFixtureDispatchBlocked(t, db, op.ID, 0, fixture.writes.Load)
}

func invalidateFixtureDispatch(t *testing.T, db *sql.DB, change string) {
	t.Helper()
	pitrExec(t, db, `CREATE OR REPLACE FUNCTION fixture_invalidate_dispatch() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
	    `+change+`
	    RETURN NEW;
	END $$;
	CREATE TRIGGER fixture_invalidate_dispatch AFTER UPDATE OF status ON cmp_instance_operations
	    FOR EACH ROW WHEN (OLD.status='queued' AND NEW.status='applying')
	    EXECUTE FUNCTION fixture_invalidate_dispatch()`)
}

func assertFixtureDispatchBlocked(t *testing.T, db *sql.DB, operation string, priorWrites int32, writes func() int32) {
	t.Helper()
	waitPITRDone(t, db, operation)
	var status, reason string
	var preflightRecorded, providerEvent bool
	if err := db.QueryRowContext(t.Context(), `SELECT o.status,o.outcome_reason,
		EXISTS (SELECT 1 FROM cmp_instance_operation_events e WHERE e.operation_id=o.operation_id AND e.status='applying'),
		o.provider_request_id IS NOT NULL OR EXISTS (SELECT 1 FROM cmp_instance_operation_events e
		    WHERE e.operation_id=o.operation_id AND e.status IN ('observing','succeeded'))
		FROM cmp_instance_operations o WHERE o.operation_id=$1`, operation).Scan(&status, &reason, &preflightRecorded, &providerEvent); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || reason != "dispatch_unavailable" || !preflightRecorded || providerEvent || writes() != priorWrites {
		t.Fatalf("invalidated dispatch ended as %s/%s, recorded=%t, provider evidence=%t, writes=%d",
			status, reason, preflightRecorded, providerEvent, writes()-priorWrites)
	}
}
