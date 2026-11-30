package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
)

const EffectIDMigration = "0140_operation_effect_id"

const TerminalEventTimeMigration = "0141_operation_terminal_event_time"

const DispatchRevisionMigration = "0196_operation_dispatch_revisions"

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
	Sequence               int64     `json:"sequence,string"`
	Status                 string    `json:"status"`
	RecordedAt             time.Time `json:"recorded_at"`
	DispatchWorkerRevision string    `json:"dispatch_worker_revision,omitempty"`
}

type EventPage struct {
	Events         []OperationEvent `json:"events"`
	NextAfter      int64            `json:"next_after,string"`
	HasMore        bool             `json:"has_more"`
	TerminalStatus string           `json:"-"`
}

func (s Store) Events(ctx context.Context, token string, scope identity.Scope, id string, after int64, limit int) (EventPage, error) {
	return s.events(ctx, token, scope, id, after, limit, false)
}

func (s Store) StreamEvents(ctx context.Context, token string, scope identity.Scope, id string, after int64, limit int) (EventPage, error) {
	return s.events(ctx, token, scope, id, after, limit, true)
}

func (s Store) events(ctx context.Context, token string, scope identity.Scope, id string, after int64, limit int, checkTerminal bool) (EventPage, error) {
	if !operationKey.MatchString(id) || after < 0 || limit < 1 || limit > 100 {
		return EventPage{}, ErrInvalid
	}
	page := EventPage{Events: []OperationEvent{}, NextAfter: after}
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) (retErr error) {
		actor, err := operationActor(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT CASE WHEN $4 AND $5::bigint>0 AND o.status IN ('succeeded','failed') AND o.status=(
			SELECT CASE WHEN e.event_id=$5 THEN e.status END FROM cmp_instance_operation_events e
			WHERE e.operation_id=o.operation_id ORDER BY e.event_id DESC LIMIT 1
		) THEN o.status ELSE '' END FROM cmp_instance_operations o
			WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3)`, actor.Tenant, actor.Project, id, checkTerminal, after).Scan(&page.TerminalStatus)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		if page.TerminalStatus != "" {
			return nil
		}
		rows, err := tx.QueryContext(ctx, `SELECT event_id,status,recorded_at,COALESCE(dispatch_worker_revision,'') FROM cmp_instance_operation_events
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
			var event OperationEvent
			if err := rows.Scan(&event.Sequence, &event.Status, &event.RecordedAt, &event.DispatchWorkerRevision); err != nil {
				return err
			}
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

func recordOperationEvent(ctx context.Context, tx *sql.Tx, id, status, workerRevision string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_instance_operation_events (operation_id,status,dispatch_worker_revision)
		VALUES ($1,$2,NULLIF($3,''))`, id, status, workerRevision)
	return err
}

func auditPreDispatchEnd(ctx context.Context, tx *sql.Tx, id, tenant, reason, principal string) error {
	_, err := tx.ExecContext(ctx, `SELECT cmp_audit_workflow($1,$2,'operation',$3,NULLIF($4,''),statement_timestamp(),false)`,
		id, tenant, reason, principal)
	return err
}
