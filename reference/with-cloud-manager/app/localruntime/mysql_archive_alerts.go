package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const MySQLArchiveAlertsMigration = "0464_local_mysql_archive_alerts"

func MigrateMySQLArchiveAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, MySQLArchiveAlertsMigration)
}

func EvaluateMySQLArchiveAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalMySQLArchiveAlerts(), tenant, project,
		int64(connectorHeartbeatTimeout/time.Second))
	return err
}
