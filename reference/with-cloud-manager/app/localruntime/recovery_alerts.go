package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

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
	if _, err = tx.ExecContext(ctx, migrations.LocalRecoveryAlerts(), tenant, project, string(latest)); err != nil {
		return err
	}
	pending, err := overdueRecoveries(ctx, tx, tenant, project)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, migrations.LocalRecoveryOverdue(), tenant, project, string(pending))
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

const RecoveryOverdueMigration = "0484_local_recovery_overdue"

func MigrateRecoveryOverdue(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, RecoveryOverdueMigration)
}

func overdueRecoveries(ctx context.Context, tx *sql.Tx, tenant, project string) (payload []byte, retErr error) {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp()`).Scan(&now); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, migrations.LocalRecoveryPending(), tenant, project)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	type candidate struct {
		Connector string `json:"connector_id"`
		ID        string `json:"operation_id"`
		SHA       string `json:"sha"`
	}
	pending := make([]candidate, 0)
	for rows.Next() {
		entry, err := scanRecoveryLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		entry.assessDeadline(now)
		if entry.matchesOutcome("overdue") {
			pending = append(pending, candidate{entry.Connector, entry.ID, entry.planSHA})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(pending)
}
