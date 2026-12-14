package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const WorkloadSourceAlertsMigration = "0435_workload_source_alerts"

func MigrateWorkloadSourceAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, WorkloadSourceAlertsMigration)
}

func EvaluateWorkloadSourceAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.WorkloadSourceAlerts(), tenant, project, int64(connectorHeartbeatTimeout/time.Second))
	return err
}
