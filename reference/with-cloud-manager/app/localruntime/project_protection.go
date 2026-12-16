package localruntime

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

type nativeProjectProtection struct {
	Connector      string                `json:"connector"`
	Backup         *projectBackupSummary `json:"backup,omitempty"`
	Restore        *recoveryLedgerEntry  `json:"restore,omitempty"`
	OverdueAlertID *string               `json:"overdue_alert_id,omitempty"`
	AlertID        *string               `json:"alert_id,omitempty"`
}

type projectBackupSummary struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

func readProjectProtection(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector, name string) (nativeProjectProtection, error) {
	result := nativeProjectProtection{Connector: connector}
	var now time.Time
	var id, status *string
	var created *time.Time
	if err := tx.QueryRowContext(ctx, migrations.LocalProjectProtection(), scope.Tenant, scope.Project, connector, name).Scan(&now, &id, &status, &created, &result.AlertID, &result.OverdueAlertID); err != nil {
		return result, err
	}
	if id != nil && status != nil && created != nil {
		result.Backup = &projectBackupSummary{ID: *id, Status: *status, CreatedAt: *created}
	}
	query := recoveryLedgerQuery{Connector: connector, Target: name, Kind: "site-project-data-restore"}
	entries, err := query.readBatch(ctx, tx, scope, recoveryLedgerCursor{}, 1)
	if err != nil {
		return result, err
	}
	if len(entries) > 0 {
		result.Restore = &entries[0]
		result.Restore.assessDeadline(now)
	}
	return result, nil
}
