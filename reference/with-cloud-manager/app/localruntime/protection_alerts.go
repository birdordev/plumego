package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const ProtectionScheduleAlertsMigration = "0461_local_protection_schedule_alerts"

func MigrateProtectionScheduleAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, ProtectionScheduleAlertsMigration)
}

func EvaluateProtectionScheduleAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalProtectionScheduleAlerts(), tenant, project,
		int64(connectorHeartbeatTimeout/time.Second), int64(protectionScheduleGrace/time.Second))
	return err
}
