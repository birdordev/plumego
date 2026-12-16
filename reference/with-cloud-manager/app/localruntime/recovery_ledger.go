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
	planSHA           string
	Connector         string                  `json:"connector"`
	ID                string                  `json:"id"`
	Kind              string                  `json:"kind"`
	Target            string                  `json:"target"`
	Status            string                  `json:"status"`
	CreatedAt         time.Time               `json:"created_at"`
	ApproveUntil      *time.Time              `json:"approved_until,omitempty"`
	WriteAuthorizedAt time.Time               `json:"write_authorized_at,omitzero"`
	WaitDeadlineAt    time.Time               `json:"wait_deadline_at,omitzero"`
	RTODeadlineAt     time.Time               `json:"rto_deadline_at,omitzero"`
	OverdueAsOf       time.Time               `json:"overdue_as_of,omitzero"`
	Reconciliation    bool                    `json:"reconciliation,omitempty"`
	ReceiptState      string                  `json:"receipt_state,omitempty"`
	Budget            *recoveryLedgerBudget   `json:"budget,omitempty"`
	Measurement       *recoveryMeasurement    `json:"measurement,omitempty"`
	Timeline          *recoveryLedgerTimeline `json:"timeline,omitempty"`
}

type recoveryLedgerCursor struct {
	CreatedAt   time.Time `json:"at"`
	Connector   string    `json:"connector"`
	ID          string    `json:"id"`
	AsOf        time.Time `json:"as_of,omitzero"`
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
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		cursor, err := query.cursor(scope)
		if err != nil {
			return err
		}
		var now time.Time
		if err := tx.QueryRowContext(ctx, `SELECT transaction_timestamp()`).Scan(&now); err != nil {
			return err
		}
		if cursor.AsOf.After(now) {
			return ErrInvalid
		}
		if cursor.AsOf.IsZero() {
			cursor.AsOf = now.UTC()
		}
		for {
			batch, err := query.readBatch(ctx, tx, scope, cursor, recoveryLedgerLimit+1)
			if err != nil {
				return err
			}
			for _, entry := range batch {
				cursor.CreatedAt, cursor.Connector, cursor.ID = entry.CreatedAt, entry.Connector, entry.ID
				entry.assessDeadline(cursor.AsOf)
				if !entry.matchesOutcome(query.Outcome) {
					continue
				}
				if len(result.Items) == recoveryLedgerLimit {
					last := result.Items[len(result.Items)-1]
					cursor.CreatedAt, cursor.Connector, cursor.ID = last.CreatedAt, last.Connector, last.ID
					raw, err := json.Marshal(cursor)
					if err != nil {
						return err
					}
					result.Next = base64.RawURLEncoding.EncodeToString(raw)
					return nil
				}
				result.Items = append(result.Items, entry)
			}
			if len(batch) <= recoveryLedgerLimit {
				return nil
			}
		}
	})
	return result, err
}

func (query recoveryLedgerQuery) readBatch(ctx context.Context, tx *sql.Tx, scope identity.Scope, cursor recoveryLedgerCursor, limit int) (batch []recoveryLedgerEntry, resultErr error) {
	var after *time.Time
	if !cursor.CreatedAt.IsZero() {
		after = &cursor.CreatedAt
	}
	rows, err := tx.QueryContext(ctx, migrations.LocalRecoveryLedger(), scope.Tenant, scope.Project,
		query.Connector, query.Kind, query.Status, after, cursor.Connector, cursor.ID, query.Outcome, query.From, query.Before, query.Target, limit)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	for rows.Next() {
		entry, err := scanRecoveryLedgerEntry(rows)
		if err != nil {
			return nil, err
		}
		batch = append(batch, entry)
	}
	return batch, rows.Err()
}

func scanRecoveryLedgerEntry(rows *sql.Rows) (recoveryLedgerEntry, error) {
	var entry recoveryLedgerEntry
	var plan, receipt, evidence []byte
	var op Operation
	if err := rows.Scan(&entry.Connector, &entry.ID, &entry.Status, &entry.CreatedAt, &entry.ApproveUntil, &op.WriteAuthorizedAt, &plan, &receipt, &evidence, &entry.Reconciliation); err != nil {
		return entry, err
	}
	if err := json.Unmarshal(plan, &op.Plan); err != nil {
		return entry, errors.Join(errRecoveryLedgerEvidence, err)
	}
	entry.Kind, entry.Target = op.Plan.Kind, op.Plan.Target
	if entry.Kind == projectReleaseKind {
		entry.Kind = "site-project-data-restore"
		if op.WriteAuthorizedAt != nil {
			entry.WriteAuthorizedAt = op.WriteAuthorizedAt.UTC()
		}
	}
	entry.CreatedAt = entry.CreatedAt.UTC()
	if entry.ApproveUntil != nil {
		until := entry.ApproveUntil.UTC()
		entry.ApproveUntil = &until
	}
	op.ID, op.Status = entry.ID, entry.Status
	entry.planSHA = op.Plan.SHA256
	// 原操作单保持原样，台账将损坏或错配的回执显式标记为待核对。
	if err := entry.verifyMeasurements(op, receipt, evidence); err != nil {
		if !errors.Is(err, errRecoveryLedgerEvidence) {
			return entry, err
		}
		entry.ReceiptState = "unverified"
		err = entry.setMeasurements(op.Plan.Manifest, op.Plan.SHA256, nil)
		return entry, err
	}
	return entry, nil
}

func (e *recoveryLedgerEntry) verifyMeasurements(op Operation, receipt, evidence []byte) error {
	var r OperationReceipt
	if len(receipt) > 0 {
		if err := json.Unmarshal(receipt, &r); err != nil {
			return errors.Join(errRecoveryLedgerEvidence, err)
		}
		e.ReceiptState = r.State
	}
	if len(evidence) > 0 && !op.validStoredRecovery(r, time.Now()) {
		return errRecoveryLedgerEvidence
	}
	measured := *e
	if err := measured.setMeasurements(op.Plan.Manifest, op.Plan.SHA256, evidence); err != nil {
		return err
	}
	if measured.Budget != nil && measured.Measurement == nil && (op.Status == operationSucceeded || r.State == recoveryObjectivesMissed) {
		return errRecoveryLedgerEvidence
	}
	*e = measured
	return nil
}
