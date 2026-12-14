package delivery

import (
	"context"
	"database/sql"
	"errors"
)

func (s Store) beginSMSDispatch(ctx context.Context, c claim) (bool, error) {
	var lease string
	err := s.db.QueryRowContext(ctx, `INSERT INTO cmp_sms_dispatch_guards (sink_id,event_id,lease_token)
		SELECT o.sink_id,o.public_id,o.lease_token
		FROM cmp_operation_event_outbox o JOIN cmp_operation_event_sinks s USING (sink_id)
		WHERE (o.sink_id,o.public_id,o.lease_token)=($1,$2::uuid,$3)
			AND o.lease_until>clock_timestamp() AND o.failed_at IS NULL AND o.delivered_at IS NULL
			AND s.enabled AND s.alert_chat_channel='tencent_sms'
		FOR UPDATE OF o
		ON CONFLICT DO NOTHING RETURNING lease_token`, c.sink, c.id, c.token).Scan(&lease)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (p *Publisher) sendSMS(ctx context.Context, d Destination, c claim) error {
	query, stopQuery := context.WithTimeout(ctx, publisherQueryTimeout)
	started, err := p.store.beginSMSDispatch(query, c)
	stopQuery()
	if err != nil {
		return err
	}
	if !started {
		return p.settleDelivery(ctx, c, settlement{state: "failed", reason: smsUnconfirmed})
	}
	sendCtx, stopSend := context.WithTimeout(ctx, sendTimeout)
	result, rejected := d.tencentSMS.send(sendCtx, &p.client, c)
	stopSend()
	if rejected {
		cleanup, stopCleanup := context.WithTimeout(context.WithoutCancel(ctx), publisherQueryTimeout)
		defer stopCleanup()
		_, err := p.store.db.ExecContext(cleanup, `DELETE FROM cmp_sms_dispatch_guards
			WHERE (sink_id,event_id,lease_token)=($1,$2::uuid,$3)`, c.sink, c.id, c.token)
		if err != nil {
			return err
		}
	}
	return p.settleDelivery(ctx, c, result)
}
