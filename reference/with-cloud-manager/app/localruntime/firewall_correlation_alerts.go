package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const FirewallCorrelationAlertsMigration = "0449_local_firewall_correlation_alerts"

func MigrateFirewallCorrelationAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, FirewallCorrelationAlertsMigration)
}

func EvaluateFirewallCorrelationAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, migrations.LocalFirewallCorrelationAlerts(), tenant, project)
	return err
}
