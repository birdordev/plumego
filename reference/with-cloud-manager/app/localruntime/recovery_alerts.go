package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const RecoveryAlertsMigration = "0481_local_recovery_alerts"

func MigrateRecoveryAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, RecoveryAlertsMigration)
}

func EvaluateRecoveryAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalRecoveryAlerts(), tenant, project)
	return err
}
