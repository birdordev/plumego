package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const ProtectionScheduleAlertsMigration = "0461_local_protection_schedule_alerts"
const ProtectionInterruptedAlertsMigration = "0477_local_protection_interrupted_alerts"

func MigrateProtectionScheduleAlerts(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, ProtectionScheduleAlertsMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, ProtectionInterruptedAlertsMigration)
}

func EvaluateProtectionScheduleAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalProtectionScheduleAlerts(), tenant, project,
		int64(connectorHeartbeatTimeout/time.Second), int64(protectionScheduleGrace/time.Second))
	return err
}
