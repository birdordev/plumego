package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/migrations"
)

const RecoveryAlertsMigration = "0481_local_recovery_alerts"

func MigrateRecoveryAlerts(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, RecoveryAlertsMigration)
}

func EvaluateRecoveryAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	latest, err := verifiedRecoveryAlerts(ctx, tx, tenant, project)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, migrations.LocalRecoveryAlerts(), tenant, project, string(latest))
	return err
}

func verifiedRecoveryAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) (payload []byte, retErr error) {
	rows, err := tx.QueryContext(ctx, migrations.LocalRecoveryLatest(), tenant, project)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	type result struct {
		Connector string `json:"connector_id"`
		ID        string `json:"operation_id"`
		Outcome   string `json:"outcome"`
	}
	latest := make([]result, 0)
	for rows.Next() {
		entry, err := scanRecoveryLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		latest = append(latest, result{entry.Connector, entry.ID, entry.verifiedOutcome()})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(latest)
}
