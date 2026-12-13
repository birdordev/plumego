package alerts

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

type AlertDeliveryRetry struct {
	ID         string    `json:"id"`
	Sink       string    `json:"sink"`
	FailedAt   time.Time `json:"failed_at"`
	RequeuedAt time.Time `json:"requeued_at"`
}

func (s Store) RetryAlertDelivery(ctx context.Context, token string, scope identity.Scope, sink, id string, failedAt time.Time) (AlertDeliveryRetry, error) {
	result := AlertDeliveryRetry{ID: id, Sink: sink, FailedAt: failedAt.UTC()}
	if !deliverySinkID.MatchString(sink) || !alertID.MatchString(id) || !validDeliveryTime(failedAt) {
		return result, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		key := []any{scope.Tenant, scope.Project, sink, id, result.FailedAt}
		err = tx.QueryRowContext(ctx, `SELECT requeued_at FROM cmp_project_alert_delivery_retries
			WHERE (tenant_id,project_id,sink_id,event_id,failed_at)=($1,$2,$3,$4::uuid,$5)`, key...).Scan(&result.RequeuedAt)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		item, err := scanDeliveryFailure(tx.QueryRowContext(ctx, `SELECT `+deliveryFailureColumns+`,`+deliveryRetryEligible+`,NULL::timestamptz,'failed'
			FROM cmp_operation_event_sinks s JOIN cmp_operation_event_outbox o USING (sink_id)
			JOIN cmp_project_alerts a ON (a.alert_id,a.tenant_id,a.project_id)=(o.alert_id,s.tenant_id,s.project_id)
			WHERE (s.tenant_id,s.project_id,s.sink_id,o.public_id,o.failed_at)=($1,$2,$3,$4::uuid,$5)
			FOR SHARE OF s,a FOR NO KEY UPDATE OF o`, key...))
		if errors.Is(err, sql.ErrNoRows) || err == nil && !item.RetryAvailable {
			return ErrDeliveryRetryConflict
		}
		if err != nil {
			return err
		}
		return requeueAlertDelivery(ctx, tx, actor, item, &result)
	})
	result.RequeuedAt = result.RequeuedAt.UTC()
	return result, err
}

func requeueAlertDelivery(ctx context.Context, tx *sql.Tx, actor identity.Scope, item AlertDeliveryFailure, result *AlertDeliveryRetry) error {
	err := tx.QueryRowContext(ctx, `UPDATE cmp_operation_event_outbox SET attempts=0,available_at=clock_timestamp(),
		failed_at=NULL,failure=NULL,http_status=NULL
		WHERE (sink_id,public_id,failed_at)=($1,$2::uuid,$3) AND delivered_at IS NULL AND lease_token IS NULL
		RETURNING available_at`, item.Sink, item.ID, item.FailedAt).Scan(&result.RequeuedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDeliveryRetryConflict
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_alert_delivery_retries
		(tenant_id,project_id,sink_id,event_id,failed_at,requeued_at,alert_id,topic,channel,rule,attempts,reason,http_status,actor_id)
		VALUES ($1,$2,$3,$4::uuid,$5,$6,$7::uuid,$8,$9,$10,$11,$12,$13,$14)`,
		actor.Tenant, actor.Project, item.Sink, item.ID, item.FailedAt, result.RequeuedAt, item.AlertID, item.Topic,
		item.Channel, item.Rule, item.Attempts, item.Reason, item.HTTPStatus, actor.Principal)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at)
		VALUES ($1,$2,'alert','delivery_requeued',$3,'alert-delivery','',$4,'queued',$5)`,
		actor.Tenant, actor.Project, item.ID, actor.Principal, result.RequeuedAt)
	return err
}
