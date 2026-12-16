package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const PostgresWALAlertsMigration = "0465_local_postgres_wal_alerts"

func MigratePostgresWALAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, PostgresWALAlertsMigration)
}

func EvaluatePostgresWALAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalPostgresWALAlerts(), tenant, project,
		int64(connectorHeartbeatTimeout/time.Second), int64(postgresWALSampleMaxAge/time.Second))
	return err
}

const postgresWALSampleMaxAge = 2 * time.Minute
