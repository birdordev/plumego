package operations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"with-cloud-manager/internal/dbschema"
)

const WorkerTenantMigration = "0149_operation_worker_tenant"
const LatencyCohortIndexMigration = "0182_operation_latency_cohort_index"

var ErrWorkerTenantIndexConflict = errors.New("tenant worker index definition conflicts with migration")
var ErrLatencyCohortIndexConflict = errors.New("operation latency cohort index definition conflicts with migration")

// MigrateWorkerTenantIndexes builds the two per-tenant reservation partial indexes online.
func MigrateWorkerTenantIndexes(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, WorkerTenantMigration, func(ctx context.Context, conn *sql.Conn) error {
		for _, index := range []dbschema.OnlineIndex{
			{Name: "cmp_operation_tasks_tenant_ready", Table: "cmp_operation_tasks", Conflict: ErrWorkerTenantIndexConflict,
				Definition: " USING btree (tenant_id, topic, available_at) WHERE (status = 'queued'::text)"},
			{Name: "cmp_operation_tasks_tenant_lease", Table: "cmp_operation_tasks", Conflict: ErrWorkerTenantIndexConflict,
				Definition: " USING btree (tenant_id, topic, lease_until) WHERE (status = 'leased'::text)"},
		} {
			if err := index.Ensure(ctx, conn); err != nil {
				return fmt.Errorf("index %s: %w", index.Name, err)
			}
		}
		return nil
	})
}

// MigrateLatencyCohortIndex builds the latency-verification index by account, region and action online.
func MigrateLatencyCohortIndex(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, LatencyCohortIndexMigration, func(ctx context.Context, conn *sql.Conn) error {
		index := dbschema.OnlineIndex{Name: "cmp_project_operation_latency_cohort", Table: "cmp_instance_operations",
			Conflict:   ErrLatencyCohortIndexConflict,
			Definition: " USING btree (tenant_id, project_id, account_id, region, action, created_at DESC, operation_id DESC)"}
		return index.Ensure(ctx, conn)
	})
}
