package localruntime

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/migrations"
)

const RecoveryLedgerMigration = "0425_local_recovery_ledger"
const ProjectDataRestoreLedgerMigration = "0459_local_project_data_restore_ledger"
const recoveryLedgerLimit = 50

type recoveryLedgerQuery struct {
	Connector string
	Target    string
	Kind      string
	Status    string
	Outcome   string
	From      *time.Time
	Before    *time.Time
	After     string
}

type recoveryLedgerPage struct {
	Items []recoveryLedgerEntry `json:"items"`
	Next  string                `json:"next,omitempty"`
}

type recoveryLedgerEntry struct {
	Connector    string                  `json:"connector"`
	ID           string                  `json:"id"`
	Kind         string                  `json:"kind"`
	Target       string                  `json:"target"`
	Status       string                  `json:"status"`
	CreatedAt    time.Time               `json:"created_at"`
	ApproveUntil *time.Time              `json:"approved_until,omitempty"`
	ReceiptState string                  `json:"receipt_state,omitempty"`
	Budget       *recoveryLedgerBudget   `json:"budget,omitempty"`
	Measurement  *recoveryMeasurement    `json:"measurement,omitempty"`
	Timeline     *recoveryLedgerTimeline `json:"timeline,omitempty"`
}

type recoveryLedgerCursor struct {
	CreatedAt   time.Time `json:"at"`
	Connector   string    `json:"connector"`
	ID          string    `json:"id"`
	Fingerprint string    `json:"scope"`
}

func (q recoveryLedgerQuery) cursor(scope identity.Scope) (recoveryLedgerCursor, error) {
	filter := scope.Tenant + "\x00" + scope.Project + "\x00" + q.Connector + "\x00" + q.Kind + "\x00" + q.Status
	if q.Target != "" {
		filter += "\x00target=" + q.Target
	}
	if q.Outcome != "" {
		filter += "\x00" + q.Outcome
	}
	if q.From != nil {
		filter += "\x00from=" + q.From.Format(time.DateOnly)
	}
	if q.Before != nil {
		filter += "\x00before=" + q.Before.Format(time.DateOnly)
	}
	fingerprint := digest([]byte(filter))
	if q.After == "" {
		return recoveryLedgerCursor{Fingerprint: fingerprint}, nil
	}
	var cursor recoveryLedgerCursor
	if len(q.After) > 1024 {
		return cursor, ErrInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(q.After)
	if err != nil || json.Unmarshal(raw, &cursor) != nil || cursor.CreatedAt.IsZero() ||
		cursor.Fingerprint != fingerprint || !validLabel.MatchString(cursor.ID) || !validLabel.MatchString(cursor.Connector) {
		return recoveryLedgerCursor{}, ErrInvalid
	}
	return cursor, nil
}

func (s Store) recoveryLedger(ctx context.Context, token string, scope identity.Scope, query recoveryLedgerQuery) (recoveryLedgerPage, error) {
	result := recoveryLedgerPage{Items: make([]recoveryLedgerEntry, 0, recoveryLedgerLimit)}
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) (resultErr error) {
		cursor, err := query.cursor(scope)
		if err != nil {
			return err
		}
		var after *time.Time
		if !cursor.CreatedAt.IsZero() {
			after = &cursor.CreatedAt
		}
		rows, err := tx.QueryContext(ctx, migrations.LocalRecoveryLedger(), scope.Tenant, scope.Project,
			query.Connector, query.Kind, query.Status, after, cursor.Connector, cursor.ID, query.Outcome,
			query.From, query.Before, query.Target)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
		for rows.Next() {
			if len(result.Items) == recoveryLedgerLimit {
				last := result.Items[len(result.Items)-1]
				cursor.CreatedAt, cursor.Connector, cursor.ID = last.CreatedAt, last.Connector, last.ID
				raw, err := json.Marshal(cursor)
				if err != nil {
					return err
				}
				result.Next = base64.RawURLEncoding.EncodeToString(raw)
				break
			}
			entry, err := scanRecoveryLedgerEntry(rows)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, entry)
		}
		return rows.Err()
	})
	return result, err
}

func scanRecoveryLedgerEntry(rows *sql.Rows) (recoveryLedgerEntry, error) {
	var entry recoveryLedgerEntry
	var manifest, fingerprint string
	var evidence []byte
	if err := rows.Scan(&entry.Connector, &entry.ID, &entry.Kind, &entry.Target, &entry.Status,
		&entry.CreatedAt, &entry.ApproveUntil, &entry.ReceiptState, &manifest, &fingerprint, &evidence); err != nil {
		return entry, err
	}
	entry.CreatedAt = entry.CreatedAt.UTC()
	if entry.ApproveUntil != nil {
		until := entry.ApproveUntil.UTC()
		entry.ApproveUntil = &until
	}
	err := entry.setMeasurements(manifest, fingerprint, evidence)
	return entry, err
}
