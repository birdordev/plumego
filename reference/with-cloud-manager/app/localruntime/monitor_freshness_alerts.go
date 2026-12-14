package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const MonitorFreshnessAlertsMigration = "0434_local_monitor_freshness_alerts"
const hostSamplingTimeout = 5 * time.Minute

func MigrateMonitorFreshnessAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, MonitorFreshnessAlertsMigration)
}

func EvaluateMonitorFreshnessAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalMonitorFreshnessAlerts(), tenant, project,
		int64(connectorHeartbeatTimeout/time.Second), int64(hostSamplingTimeout/time.Second))
	return err
}
