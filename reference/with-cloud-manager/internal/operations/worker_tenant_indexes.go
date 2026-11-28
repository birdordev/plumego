package operations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"with-cloud-manager/internal/dbschema"
)

const WorkerTenantMigration = "0149_operation_worker_tenant"
const LatencyCohortIndexMigration = "0182_operation_latency_cohort_index"

var ErrWorkerTenantIndexConflict = errors.New("tenant worker index definition conflicts with migration")
var ErrLatencyCohortIndexConflict = errors.New("operation latency cohort index definition conflicts with migration")

// MigrateWorkerTenantIndexes builds the two per-tenant reservation partial indexes online.
func MigrateWorkerTenantIndexes(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, WorkerTenantMigration, func(ctx context.Context, conn *sql.Conn) error {
		for _, index := range []operationOnlineIndex{
			{name: "cmp_operation_tasks_tenant_ready", table: "cmp_operation_tasks", conflict: ErrWorkerTenantIndexConflict,
				definition: " USING btree (tenant_id, topic, available_at) WHERE (status = 'queued'::text)"},
			{name: "cmp_operation_tasks_tenant_lease", table: "cmp_operation_tasks", conflict: ErrWorkerTenantIndexConflict,
				definition: " USING btree (tenant_id, topic, lease_until) WHERE (status = 'leased'::text)"},
		} {
			if err := index.ensure(ctx, conn); err != nil {
				return fmt.Errorf("index %s: %w", index.name, err)
			}
		}
		return nil
	})
}

// MigrateLatencyCohortIndex builds the latency-verification index by account, region and action online.
func MigrateLatencyCohortIndex(ctx context.Context, db *sql.DB) error {
	return dbschema.ApplyOnline(ctx, db, LatencyCohortIndexMigration, func(ctx context.Context, conn *sql.Conn) error {
		index := operationOnlineIndex{name: "cmp_project_operation_latency_cohort", table: "cmp_instance_operations",
			conflict:   ErrLatencyCohortIndexConflict,
			definition: " USING btree (tenant_id, project_id, account_id, region, action, created_at DESC, operation_id DESC)"}
		return index.ensure(ctx, conn)
	})
}

type operationOnlineIndex struct {
	name, table, definition string
	conflict                error
}

type operationOnlineIndexState struct {
	schema                  string
	exists, matches, usable bool
}

func (index operationOnlineIndex) ensure(ctx context.Context, conn *sql.Conn) error {
	state, err := index.readState(ctx, conn)
	if err != nil {
		return err
	}
	if state.exists && !state.matches {
		return index.conflict
	}
	if state.usable {
		return nil
	}
	if state.exists {
		// After an interrupted build the staging index may be in the system catalog; rebuild it.

		qualified := pgx.Identifier{state.schema, index.name}.Sanitize()
		if _, err := conn.ExecContext(ctx, "DROP INDEX CONCURRENTLY "+qualified); err != nil {
			return err
		}
	}
	table := pgx.Identifier{state.schema, index.table}.Sanitize()
	name := pgx.Identifier{index.name}.Sanitize()
	statement := "CREATE INDEX CONCURRENTLY " + name + " ON " + table + index.definition
	if _, err := conn.ExecContext(ctx, statement); err != nil {
		return err
	}
	state, err = index.readState(ctx, conn)
	if err == nil && (!state.matches || !state.usable) {
		return fmt.Errorf("operation index %s did not become usable", index.name)
	}
	return err
}

func (index operationOnlineIndex) readState(ctx context.Context, conn *sql.Conn) (operationOnlineIndexState, error) {
	var state operationOnlineIndexState
	err := conn.QueryRowContext(ctx, `SELECT ns.nspname, candidate.oid IS NOT NULL,
		COALESCE(i.indrelid=target.oid AND NOT i.indisunique
			AND right(pg_get_indexdef(i.indexrelid),length($3::text))=$3,false),
		COALESCE(i.indisvalid AND i.indisready AND i.indislive,false)
		FROM pg_class target JOIN pg_namespace ns ON ns.oid=target.relnamespace
		LEFT JOIN pg_class candidate ON candidate.relnamespace=target.relnamespace AND candidate.relname=$1
		LEFT JOIN pg_index i ON i.indexrelid=candidate.oid
		WHERE target.oid=to_regclass($2)`, index.name, index.table, index.definition).
		Scan(&state.schema, &state.exists, &state.matches, &state.usable)
	return state, err
}
