package operations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func (s Store) armNodeDrainStep(ctx context.Context, task mq.Task, w work, plan nodeDrainRecord, step NodeDrainStep) (work, error) {
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRowContext(ctx, `SELECT status FROM cmp_instance_operations WHERE operation_id=$1 FOR UPDATE`, w.ID).Scan(&status); err != nil {
			return err
		}
		if status != w.Status || (status != "queued" && status != "observing") {
			return mq.ErrLeaseLost
		}
		before := w
		before.Status = "queued"
		if err := checkOperationDispatchPolicy(ctx, tx, &before); err != nil {
			return err
		}
		if err := checkNodeDrain(ctx, tx, &before); err != nil {
			return err
		}
		binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, w.actor.Tenant, w.Account)
		if err != nil {
			return err
		}
		if binding != w.binding {
			return identity.ErrAccountStale
		}
		if !plan.verified {
			if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_intents SET plan_verified_at=clock_timestamp()
				WHERE operation_id=$1 AND plan_verified_at IS NULL AND observation_reviewer=''`, w.ID)); err != nil {
				return err
			}
		}
		if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_steps SET phase='armed',
			sends=sends+1,last_armed_at=clock_timestamp() WHERE (operation_id,ordinal,phase,sends)=($1,$2,'pending',$3) AND sends<$4`,
			w.ID, step.Ordinal, step.Sends, maxNodeDrainSends)); err != nil {
			return err
		}
		if status == "queued" {
			return writeOperationTransition(ctx, tx, w.ID, "queued", "applying", "dispatch_recorded", "",
				operationEventWrite{dispatchRevision: s.dispatchRevision})
		}
		return nil
	})
	if err == nil && w.Status == "queued" {
		w.Status = "applying"
	}
	return w, err
}

func (s Store) recordNodeDrainDispatch(ctx context.Context, task mq.Task, w work, step NodeDrainStep, sendErr error) (bool, error) {
	var failure *provider.Failure
	throttled := errors.As(sendErr, &failure) && failure.Kind == provider.Throttled && failure.HTTPStatus == http.StatusTooManyRequests
	paused := throttled && step.Sends+1 < maxNodeDrainSends
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		if w.Status == "applying" {
			reason := "provider_accepted"
			if sendErr != nil {
				reason = "submission_outcome_unknown"
			}
			if throttled {
				reason = "node_drain_eviction_wait"
			}
			if err := writeTransition(ctx, tx, w.ID, "applying", "observing", reason, ""); err != nil {
				return err
			}
		}
		if !paused {
			return nil
		}
		if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_steps SET phase='pending'
			WHERE (operation_id,ordinal,phase,sends)=($1,$2,'armed',$3)`, w.ID, step.Ordinal, step.Sends+1)); err != nil {
			return err
		}
		delay := min(max(failure.RetryAfter, 15*time.Second), 24*time.Hour)
		return deferNodeDrainTask(ctx, tx, task, delay)
	})
	if err != nil {
		return false, err
	}
	if paused {
		return false, errDispatchDeferred
	}
	return true, nil
}

func (s Store) recordNodeDrainAbsence(ctx context.Context, task mq.Task, w work, step NodeDrainStep) error {
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		if err := checkNodeDrain(ctx, tx, &w); err != nil {
			return err
		}
		if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_steps SET phase='absent',observed_absent_at=clock_timestamp()
			WHERE (operation_id,ordinal,phase,sends)=($1,$2,$3,$4)`, w.ID, step.Ordinal, step.Phase, step.Sends)); err != nil {
			return err
		}
		if w.Status == "applying" {
			if err := writeTransition(ctx, tx, w.ID, "applying", "observing", "node_drain_pod_absent", ""); err != nil {
				return err
			}
		}
		return deferNodeDrainTask(ctx, tx, task, 0)
	})
	if err == nil {
		return errDispatchDeferred
	}
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}

func deferNodeDrainTask(ctx context.Context, tx *sql.Tx, task mq.Task, delay time.Duration) error {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	return deferOperation(ctx, tx, task, now.Add(delay))
}

func affectNodeDrainRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return mq.ErrLeaseLost
	}
	return err
}
