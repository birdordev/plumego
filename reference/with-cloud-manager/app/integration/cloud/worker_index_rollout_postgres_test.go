package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"with-cloud-manager/app"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceOperationWorkerPoolMigration(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	if err := app.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateWorkerTenantIndexes(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DROP VIEW cmp_operation_short_tasks, cmp_operation_long_tasks, cmp_operation_worker_pools`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM cmp_migrations WHERE version=$1`, operations.WorkerPoolsMigration); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []string{"short", "long"} {
		if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Pool: pool}); err == nil ||
			err.Error() != "operation worker pool schema is unavailable; run cloud-manager migrate" {
			t.Fatalf("%s started before pool migration: %v", pool, err)
		}
	}
	if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Pool: "all"}); err == nil || err.Error() != "cannot open profile" {
		t.Fatalf("shared worker could not reach credential loading before pool migration: %v", err)
	}
	if err := app.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []string{"short", "long"} {
		if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Pool: pool}); err == nil || err.Error() != "cannot open profile" {
			t.Fatalf("%s did not reach credential loading after pool migration: %v", pool, err)
		}
	}
	if _, err := db.ExecContext(ctx, `DROP TRIGGER cmp_register_operation_pool_tenant ON cmp_tenants;
		DROP FUNCTION cmp_register_operation_pool_tenant();
		DROP TABLE cmp_operation_short_tenant_dispatch, cmp_operation_long_tenant_dispatch;
		INSERT INTO cmp_tenants VALUES ('before-pool-rotation');
		UPDATE cmp_operation_tenant_dispatch SET last_turn=DEFAULT WHERE tenant_id='before-pool-rotation'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM cmp_migrations WHERE version=$1`, operations.WorkerPoolRotationMigration); err != nil {
		t.Fatal(err)
	}
	for _, pool := range []string{"short", "long"} {
		if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Pool: pool}); err == nil ||
			err.Error() != "operation worker pool rotation schema is unavailable; run cloud-manager migrate" {
			t.Fatalf("shared %s worker started before independent rotation migration: %v", pool, err)
		}
		if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Pool: pool, Tenant: "before-pool-rotation"}); err == nil ||
			err.Error() != "cannot open profile" {
			t.Fatalf("dedicated %s worker unexpectedly required pool rotation: %v", pool, err)
		}
	}
	if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Pool: "all"}); err == nil || err.Error() != "cannot open profile" {
		t.Fatalf("all-pool worker unexpectedly required pool rotation: %v", err)
	}
	if err := app.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('after-pool-rotation')`); err != nil {
		t.Fatal(err)
	}
	var copied, initialized int
	if err := db.QueryRowContext(ctx, `SELECT
		count(*) FILTER (WHERE shared.tenant_id='before-pool-rotation' AND shared.last_turn>0
			AND short.last_turn=shared.last_turn AND long.last_turn=shared.last_turn),
		count(*) FILTER (WHERE shared.tenant_id='after-pool-rotation' AND shared.last_turn IS NULL
			AND short.last_turn IS NULL AND long.last_turn IS NULL)
		FROM cmp_operation_tenant_dispatch AS shared
		JOIN cmp_operation_short_tenant_dispatch AS short USING (tenant_id)
		JOIN cmp_operation_long_tenant_dispatch AS long USING (tenant_id)`).Scan(&copied, &initialized); err != nil || copied != 1 || initialized != 1 {
		t.Fatalf("pool migration lost existing or new tenant turns: copied=%d initialized=%d err=%v", copied, initialized, err)
	}
	for _, migration := range []struct{ version, message string }{
		{operations.DispatchRevisionMigration, "operation dispatch revision schema"},
		{operations.TencentSQLServerRegionalFileRecoveryMigration, "database backup operation schema"},
	} {
		if _, err := db.ExecContext(ctx, `DELETE FROM cmp_migrations WHERE version=$1`, migration.version); err != nil {
			t.Fatal(err)
		}
		if err := cloud.RunWorker(ctx, db, cloud.WorkerConfig{Mode: "dispatch"}); err == nil ||
			err.Error() != migration.message+" is unavailable; run cloud-manager migrate" {
			t.Fatalf("dispatch worker did not report missing migration %s: %v", migration.version, err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO cmp_migrations(version) VALUES ($1)`, migration.version); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAcceptanceWorkerTenantIndexesDuringWrites(t *testing.T) {
	db := dbtest.Open(t)
	if err := app.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	target := priorityRolloutTargets()[0]
	fixture := target.fixture()
	seedPowerDrillData(t, db, fixture, target.parked)
	app := http.TimeoutHandler(pitrAPI(t, db), 5*time.Second, "request timed out")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.serve(t, w, r)
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	profile := pitrWorkerProfile(t, fixture)
	stopWorker := startPITRWorker(t, db, profile, "dispatch", cloudFixtureTransport{endpoint, server.Client().Transport})
	defer stopWorker()

	blocker, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback() }()
	if _, err := blocker.ExecContext(t.Context(), `LOCK TABLE cmp_operation_tasks IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	ctx, interrupt := context.WithTimeout(t.Context(), 20*time.Second)
	defer interrupt()
	first := startTenantWorkerIndexMigration(ctx, db)
	awaitTenantWorkerIndexBuild(t, ctx, db, first)
	assertTenantWorkerIndexVersion(t, db, 0, 0)
	if err := cloud.RunWorker(t.Context(), db, cloud.WorkerConfig{Mode: "observe-only", Tenant: "tenant"}); err == nil ||
		err.Error() != "tenant worker indexes are unavailable; run cloud-manager migrate" {
		t.Fatalf("dedicated worker started during index migration: %v", err)
	}
	accepted := submitPITRPower(t, app, fixture, "start", "online-index-start")
	waitPITRDone(t, db, accepted.ID)
	if got := fixture.writes.Load(); got != 1 {
		t.Fatalf("cloud fixture received %d dispatches during index migration", got)
	}
	interrupt()
	if err := <-first; err == nil {
		t.Fatal("interrupted build was reported successful")
	}
	assertTenantWorkerIndexVersion(t, db, 0, 0)
	var invalidOID int64
	if err := db.QueryRowContext(t.Context(), `SELECT indexrelid::bigint FROM pg_index
		WHERE indexrelid=to_regclass('cmp_operation_tasks_tenant_ready') AND NOT indisvalid`).Scan(&invalidOID); err != nil {
		t.Fatalf("expected an invalid index from the interrupted build: %v", err)
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}

	restart, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	a, b := startTenantWorkerIndexMigration(restart, db), startTenantWorkerIndexMigration(restart, db)
	if err := <-a; err != nil {
		t.Fatal(err)
	}
	if err := <-b; err != nil {
		t.Fatal(err)
	}
	assertTenantWorkerIndexVersion(t, db, 1, 2)
	var readyOID int64
	if err := db.QueryRowContext(t.Context(), `SELECT to_regclass('cmp_operation_tasks_tenant_ready')::bigint`).Scan(&readyOID); err != nil || readyOID == invalidOID {
		t.Fatalf("the interrupted index was not replaced: %d, %v", readyOID, err)
	}
	if replay := submitPITRPower(t, app, fixture, "start", "online-index-start"); replay.ID != accepted.ID || fixture.writes.Load() != 1 {
		t.Fatalf("original operation did not survive migration: %+v", replay)
	}
}

func startTenantWorkerIndexMigration(ctx context.Context, db *sql.DB) <-chan error {
	done := make(chan error, 1)
	go func() { done <- operations.MigrateWorkerTenantIndexes(ctx, db) }()
	return done
}

func awaitTenantWorkerIndexBuild(t *testing.T, ctx context.Context, db *sql.DB, done <-chan error) {
	t.Helper()
	ticks := time.NewTicker(25 * time.Millisecond)
	defer ticks.Stop()
	for {
		var waiting bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_progress_create_index
			WHERE relid=to_regclass('cmp_operation_tasks') AND phase='waiting for writers before build')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("index migration completed while the first writer held the table: %v", err)
		case <-ctx.Done():
			t.Fatalf("index migration did not enter concurrent build: %v", ctx.Err())
		case <-ticks.C:
		}
	}
}

func assertTenantWorkerIndexVersion(t *testing.T, db *sql.DB, versions, indexes int) {
	t.Helper()
	var recorded, valid int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_migrations WHERE version=$1),
		(SELECT count(*) FROM pg_index WHERE indexrelid IN (to_regclass('cmp_operation_tasks_tenant_ready'),
			to_regclass('cmp_operation_tasks_tenant_lease')) AND indisvalid AND indisready AND indislive)`,
		operations.WorkerTenantMigration).Scan(&recorded, &valid)
	if err != nil || recorded != versions || valid != indexes {
		t.Fatalf("index migration state versions=%d indexes=%d: %v", recorded, valid, err)
	}
}
