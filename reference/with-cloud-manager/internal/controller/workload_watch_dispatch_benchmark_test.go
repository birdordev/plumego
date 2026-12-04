package controller

import (
	"context"
	"database/sql"
	"testing"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/migrations"
)

func BenchmarkWorkloadWatchCandidate(b *testing.B) {
	db := dbtest.Open(b)
	for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, inventory.Migrate, Migrate} {
		if err := migrate(b.Context(), db); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := db.ExecContext(b.Context(), `INSERT INTO cmp_tenants VALUES ('bench');
		INSERT INTO cmp_projects VALUES ('bench','project');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		SELECT 'bench','account-'||n,'project','tencent-cvm','profile/'||n,'provider-account-'||n,'read_only'
		FROM generate_series(1,100) AS n;
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
		SELECT 'bench','account-1','fixture-region','kubernetes-workload-watch','waiting-'||n,60,
			statement_timestamp()-interval '1 hour'+n*interval '1 microsecond'
		FROM generate_series(1,50000) AS n;
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
		SELECT 'bench','account-'||n,'fixture-region','kubernetes-workload-watch','healthy-'||n,60,
			statement_timestamp()-interval '1 minute'+n*interval '1 microsecond'
		FROM generate_series(2,100) AS n;
		ANALYZE cmp_cloud_accounts;
		ANALYZE cmp_inventory_schedules`); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct{ name, expected string }{
		{"uncontended", "waiting-1"},
		{"locked-head", "waiting-2"},
		{"saturated-account", "healthy-2"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			ctx := b.Context()
			switch tc.name {
			case "locked-head":
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				b.Cleanup(func() { _ = tx.Rollback() })
				if _, err := tx.ExecContext(ctx, "SELECT schedule_id FROM cmp_inventory_schedules WHERE target_id='waiting-1' FOR UPDATE"); err != nil {
					b.Fatal(err)
				}
			case "saturated-account":
				if _, err := db.ExecContext(ctx, `UPDATE cmp_inventory_schedules SET lease_until=clock_timestamp()+interval '1 hour'
					WHERE account_id='account-1' AND target_id IN ('waiting-1','waiting-2');
					ANALYZE cmp_inventory_schedules`); err != nil {
					b.Fatal(err)
				}
			}
			var expected int64
			if err := db.QueryRowContext(ctx, "SELECT schedule_id FROM cmp_inventory_schedules WHERE target_id=$1", tc.expected).Scan(&expected); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				var id int64
				err := db.QueryRowContext(ctx, migrations.WorkloadWatchClaim(), migrations.WorkloadWatchAccountLeaseLimit-1).Scan(&id)
				if err != nil || id != expected {
					b.Fatalf("watch candidate=%d, want %d: %v", id, expected, err)
				}
			}
		})
	}
}
