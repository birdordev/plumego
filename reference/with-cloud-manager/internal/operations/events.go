package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
)

const EffectIDMigration = "0140_operation_effect_id"

const TerminalEventTimeMigration = "0141_operation_terminal_event_time"

const DispatchRevisionMigration = "0196_operation_dispatch_revisions"
const OperationPowerEvidenceMigration = "0253_operation_power_evidence"
const WorkloadHPAPreflightEvidenceMigration = "0261_workload_hpa_preflight_evidence"
const ExpiredDispatchLeaseMigration = "0353_operation_expired_dispatch_lease"

func (s Store) WithDispatchRevision(revision string) Store {
	s.dispatchRevision = revision
	return s
}

func migrateOutbox(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, "0019_operation_outbox"); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, dbschema.OperationAdmissionSinksMigration)
}

type OperationEvent struct {
	Sequence               int64                            `json:"sequence,string"`
	Status                 string                           `json:"status"`
	RecordedAt             time.Time                        `json:"recorded_at"`
	DispatchWorkerRevision string                           `json:"dispatch_worker_revision,omitempty"`
	CursorFingerprint      string                           `json:"cursor_fingerprint,omitempty"`
	PowerEvidence          *OperationEventPowerEvidence     `json:"power_evidence,omitempty"`
	PreflightEvidence      *OperationEventPreflightEvidence `json:"preflight_evidence,omitempty"`
}

type OperationEventPowerEvidence struct {
	OutcomeReason             string     `json:"outcome_reason"`
	ProviderReceiptPresent    *bool      `json:"provider_receipt_present"`
	ExpiredDispatchLeaseUntil *time.Time `json:"expired_dispatch_lease_until,omitempty"`
}

type OperationEventPreflightEvidence struct {
	OutcomeReason  string `json:"outcome_reason"`
	WorkerRevision string `json:"worker_revision"`
}

type EventPage struct {
	Events                   []OperationEvent `json:"events"`
	NextAfter                int64            `json:"next_after,string"`
	HasMore                  bool             `json:"has_more"`
	VerifiedAfterFingerprint string           `json:"verified_after_fingerprint,omitempty"`
	TerminalStatus           string           `json:"-"`
}

type EventCursor struct {
	Sequence    int64
	Fingerprint string
}

type EventCursorConflict struct {
	LastSequence int64
	Diverged     bool
}

func (e *EventCursorConflict) Error() string {
	if e.Diverged {
		return "operation event cursor does not match available history"
	}
	return "operation event cursor is ahead of available history"
}

func ValidEventCursorFingerprint(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	for _, c := range value {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CursorFingerprintFor 根据操作 ID 和事件内容计算分页指纹。
func (e OperationEvent) CursorFingerprintFor(operation string) string {
	content := fmt.Appendf(nil, "operation-event-v1\n%s\n%d\n%s\n%d\n%s",
		operation, e.Sequence, e.Status, e.RecordedAt.UnixMicro(), e.DispatchWorkerRevision)
	if p := e.PreflightEvidence; p != nil {
		content = fmt.Appendf(content, "\npreflight-v1\n%s\n%s", p.OutcomeReason, p.WorkerRevision)
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}

func (s Store) Events(ctx context.Context, token string, scope identity.Scope, id string, cursor EventCursor, limit int) (EventPage, error) {
	return s.events(ctx, token, scope, id, cursor, limit, false)
}

func (s Store) StreamEvents(ctx context.Context, token string, scope identity.Scope, id string, cursor EventCursor, limit int) (EventPage, error) {
	return s.events(ctx, token, scope, id, cursor, limit, true)
}

func (s Store) events(ctx context.Context, token string, scope identity.Scope, id string, cursor EventCursor, limit int, streamTerminalStatus bool) (EventPage, error) {
	after := cursor.Sequence
	if !operationKey.MatchString(id) || after < 0 || limit < 1 || limit > 100 {
		return EventPage{}, ErrInvalid
	}
	if cursor.Fingerprint != "" && (after == 0 || !ValidEventCursorFingerprint(cursor.Fingerprint)) {
		return EventPage{}, ErrInvalid
	}
	page := EventPage{Events: []OperationEvent{}, NextAfter: after}
	checkCursor := streamTerminalStatus || cursor.Fingerprint != ""
	err := pgstandby.WithPrimaryRead(ctx, s.db, func(tx *sql.Tx) (retErr error) {
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		var status, lastStatus string
		var lastSequence int64
		err = tx.QueryRowContext(ctx, `SELECT o.status,COALESCE(last.event_id,0),COALESCE(last.status,'')
			FROM cmp_instance_operations o LEFT JOIN LATERAL (
				SELECT e.event_id,e.status FROM cmp_instance_operation_events e WHERE $4 AND e.operation_id=o.operation_id
				ORDER BY e.event_id DESC LIMIT 1
			) last ON true WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)`,
			actor.Tenant, actor.Project, id, checkCursor && after > 0).Scan(&status, &lastSequence, &lastStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		if checkCursor && after > lastSequence {
			return &EventCursorConflict{LastSequence: lastSequence}
		}
		if cursor.Fingerprint != "" {
			event, err := scanOperationEvent(tx.QueryRowContext(ctx, `SELECT `+operationEventFields+`
				FROM cmp_instance_operation_events WHERE operation_id=$1 AND event_id=$2`, id, after))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err != nil || event.CursorFingerprintFor(id) != cursor.Fingerprint {
				return &EventCursorConflict{LastSequence: lastSequence, Diverged: true}
			}
			page.VerifiedAfterFingerprint = cursor.Fingerprint
		}
		if streamTerminalStatus && after > 0 && after == lastSequence && status == lastStatus && (status == "succeeded" || status == "failed") {
			page.TerminalStatus = status
			return nil
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+operationEventFields+` FROM cmp_instance_operation_events
			WHERE operation_id=$1 AND event_id>$2 ORDER BY event_id LIMIT $3`, id, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, rows.Close()) }()
		for rows.Next() {
			if len(page.Events) == limit {
				page.HasMore = true
				break
			}
			event, err := scanOperationEvent(rows)
			if err != nil {
				return err
			}
			event.CursorFingerprint = event.CursorFingerprintFor(id)
			page.Events = append(page.Events, event)
			page.NextAfter = event.Sequence
		}
		return rows.Err()
	})
	if err != nil {
		return EventPage{}, err
	}
	return page, nil
}

const operationEventFields = `event_id,status,recorded_at,COALESCE(dispatch_worker_revision,''),power_evidence_reason,power_receipt_present,
    COALESCE(preflight_evidence_reason,''),COALESCE(preflight_worker_revision,''),expired_dispatch_lease_until`

func scanOperationEvent(row interface{ Scan(...any) error }) (OperationEvent, error) {
	var event OperationEvent
	var reason sql.NullString
	var receipt sql.NullBool
	var expiredLease sql.NullTime
	var preflight OperationEventPreflightEvidence
	err := row.Scan(&event.Sequence, &event.Status, &event.RecordedAt, &event.DispatchWorkerRevision, &reason, &receipt,
		&preflight.OutcomeReason, &preflight.WorkerRevision, &expiredLease)
	if err != nil {
		return event, err
	}
	if reason.Valid && receipt.Valid {
		event.PowerEvidence = &OperationEventPowerEvidence{OutcomeReason: reason.String, ProviderReceiptPresent: &receipt.Bool}
		if expiredLease.Valid {
			event.PowerEvidence.ExpiredDispatchLeaseUntil = new(expiredLease.Time.UTC())
		}
	}
	if preflight.OutcomeReason != "" && preflight.WorkerRevision != "" {
		event.PreflightEvidence = &preflight
	}
	return event, nil
}

type operationEventWrite struct {
	dispatchRevision string
	preflight        OperationEventPreflightEvidence
}

func (s Store) preflightRejectionEvent(reason string) operationEventWrite {
	if s.dispatchRevision == "" {
		return operationEventWrite{}
	}
	return operationEventWrite{preflight: OperationEventPreflightEvidence{OutcomeReason: reason, WorkerRevision: s.dispatchRevision}}
}

func recordOperationEvent(ctx context.Context, tx *sql.Tx, id, status string, evidence operationEventWrite) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_instance_operation_events
		(operation_id,status,dispatch_worker_revision,preflight_evidence_reason,preflight_worker_revision)
		VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),NULLIF($5,''))`, id, status, evidence.dispatchRevision,
		evidence.preflight.OutcomeReason, evidence.preflight.WorkerRevision)
	return err
}

func auditPreDispatchEnd(ctx context.Context, tx *sql.Tx, id, tenant, reason, principal string) error {
	_, err := tx.ExecContext(ctx, `SELECT cmp_audit_workflow($1,$2,'operation',$3,NULLIF($4,''),statement_timestamp(),false)`,
		id, tenant, reason, principal)
	return err
}
