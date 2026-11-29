package delivery

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"
)

const TicketBackfillLimit = 100
const MaxTicketBackfillLimit = 500

var ErrTicketBackfillLimit = errors.New("ticket backfill limit must be between 1 and 500")

const missingTicketDelivery = `(op.tenant_id,op.project_id)=($2,$3) AND op.status='awaiting_approval'
	AND op.ticket_policy_revision IS NOT NULL
	AND NOT EXISTS (SELECT 1 FROM cmp_change_ticket_links WHERE operation_id=op.operation_id)
	AND NOT EXISTS (SELECT 1 FROM cmp_operation_approval_deadlines
		WHERE operation_id=op.operation_id AND expires_at<=clock_timestamp())
	AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events AS event
		JOIN cmp_operation_event_outbox AS queued ON (queued.sink_id,queued.sequence)=($1,event.event_id)
		WHERE event.operation_id=op.operation_id AND queued.event_type='change.ticket.requested')`

func (s Store) BackfillChangeTickets(ctx context.Context, dest Destination, limit int) (int64, error) {
	if limit < 1 || limit > MaxTicketBackfillLimit {
		return 0, ErrTicketBackfillLimit
	}
	if !dest.includeChangeTickets {
		return 0, ErrBinding
	}
	scope := []any{dest.id, dest.tenant, dest.project}
	var queued int64
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelReadCommitted}, func(tx *sql.Tx) error {
		var sink string
		if err := tx.QueryRowContext(ctx, `SELECT sink_id FROM cmp_operation_event_sinks
			WHERE (sink_id,tenant_id,project_id,endpoint_hash)=($1,$2,$3,$4)
				AND enabled AND include_change_tickets FOR SHARE`, append(scope, dest.endpointHash[:])...).Scan(&sink); err != nil {
			return bindingError(err)
		}
		ids, err := lockMissingTicketDeliveries(ctx, tx, scope, limit)
		if err != nil || len(ids) == 0 {
			return err
		}
		// Re-verify the freshly committed binding and deadline in a new snapshot after locking the operations.
		result, err := tx.ExecContext(ctx, `WITH requests AS MATERIALIZED (
			SELECT op.operation_id,first.event_id,COALESCE(existing.sequence,first.event_id) AS sequence,
				COALESCE(existing.public_id,gen_random_uuid()) AS public_id,existing.body
			FROM cmp_instance_operations AS op
			JOIN LATERAL (SELECT event_id FROM cmp_instance_operation_events WHERE operation_id=op.operation_id
				AND status='awaiting_approval' ORDER BY event_id LIMIT 1) AS first ON true
			LEFT JOIN LATERAL (
				SELECT queued.sequence,queued.public_id,queued.body
				FROM cmp_instance_operation_events AS event
				JOIN cmp_operation_event_sinks AS sink ON (sink.tenant_id,sink.project_id)=($2,$3)
				JOIN cmp_operation_event_outbox AS queued ON (queued.sink_id,queued.sequence)=(sink.sink_id,event.event_id)
				WHERE event.operation_id=op.operation_id AND queued.event_type='change.ticket.requested'
				ORDER BY queued.sequence,queued.public_id LIMIT 1
			) AS existing ON true
			WHERE op.operation_id=ANY($4::text[]) AND `+missingTicketDelivery+`
		)
		INSERT INTO cmp_operation_event_outbox (sink_id,sequence,public_id,event_type,body)
		SELECT $1,r.sequence,r.public_id,'change.ticket.requested',
			COALESCE(r.body,cmp_change_ticket_request_body(op,event,r.public_id))
		FROM requests AS r JOIN cmp_instance_operations AS op USING(operation_id)
		JOIN cmp_instance_operation_events AS event ON event.event_id=r.event_id
		ON CONFLICT (sink_id,sequence) WHERE sequence IS NOT NULL DO NOTHING`, append(scope, ids)...)
		if err != nil {
			return err
		}
		queued, err = result.RowsAffected()
		return err
	})
	if err != nil {
		return 0, err
	}
	return queued, nil
}

func lockMissingTicketDeliveries(ctx context.Context, tx *sql.Tx, scope []any, limit int) (_ []string, retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT op.operation_id FROM cmp_instance_operations AS op
		WHERE `+missingTicketDelivery+`
		AND EXISTS (SELECT 1 FROM cmp_instance_operation_events WHERE operation_id=op.operation_id AND status='awaiting_approval')
		ORDER BY op.created_at,op.operation_id LIMIT $4 FOR UPDATE OF op SKIP LOCKED`, append(scope, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
