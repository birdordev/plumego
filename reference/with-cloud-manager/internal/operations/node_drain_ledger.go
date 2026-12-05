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
		if err := checkNodeDrainDispatch(ctx, tx, w, plan); err != nil {
			return err
		}
		if !plan.verified {
			if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_intents SET plan_verified_at=clock_timestamp()
				WHERE operation_id=$1 AND plan_verified_at IS NULL AND observation_reviewer=''`, w.ID)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `SELECT set_config('cmp.node_drain_storage_guard', COALESCE(NULLIF($1,''),'-'), true)`,
			step.StorageFingerprint); err != nil {
			return err
		}
		if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_steps SET phase='armed',
			sends=sends+1,last_armed_at=clock_timestamp() WHERE (operation_id,ordinal,phase,sends)=($1,$2,'pending',$3) AND sends<$4 AND storage_fingerprint=$5`,
			w.ID, step.Ordinal, step.Sends, maxNodeDrainSends, step.StorageFingerprint)); err != nil {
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

func checkNodeDrainDispatch(ctx context.Context, tx *sql.Tx, w work, plan nodeDrainRecord) error {
	w.Status = "queued"
	if err := checkOperationDispatchPolicy(ctx, tx, &w); err != nil {
		return err
	}
	current, err := readNodeDrainIntent(ctx, tx, w.ID, false)
	if err != nil {
		return err
	}
	if current.observer.principal != "" || current.scopeID != plan.scopeID ||
		current.NodeDrainTarget != plan.NodeDrainTarget || current.Fingerprint != plan.Fingerprint ||
		current.Snapshot != plan.Snapshot || current.KubernetesVersion != plan.KubernetesVersion {
		return ErrConflict
	}
	if err := checkNodeDrainTarget(ctx, tx, &w, current); err != nil {
		return err
	}
	binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, w.actor.Tenant, w.Account)
	if err != nil {
		return err
	}
	if binding != w.binding {
		return identity.ErrAccountStale
	}
	return nil
}

func (s Store) authorizeNodeDrainWrite(ctx context.Context, task mq.Task, w work, plan nodeDrainRecord, step NodeDrainStep) error {
	expected := w.Status
	if expected == "queued" {
		expected = "applying"
	}
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		var admittedAt time.Time
		err := tx.QueryRowContext(ctx, `SELECT created_at FROM cmp_instance_operations
			WHERE (operation_id,tenant_id,status)=($1,$2,$3) FOR UPDATE`, w.ID, w.actor.Tenant, expected).Scan(&admittedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return mq.ErrLeaseLost
		}
		if err != nil {
			return err
		}
		if err := checkNodeDrainDispatch(ctx, tx, w, plan); err != nil {
			return err
		}
		var allowed bool
		err = tx.QueryRowContext(ctx, `SELECT cmp_operation_recovery_allows($1,true) AND EXISTS (
			SELECT FROM cmp_node_drain_steps AS s JOIN cmp_node_drain_intents AS i USING (operation_id)
			WHERE i.plan_verified_at IS NOT NULL AND
			(s.operation_id,s.ordinal,s.phase,s.sends,s.namespace,s.pod_name,s.pod_uid,s.storage_fingerprint)=($2,$3,'armed',$4,$5,$6,$7,$8))`,
			admittedAt, w.ID, step.Ordinal, step.Sends+1, step.Namespace, step.Name, step.UID, step.StorageFingerprint).Scan(&allowed)
		if err != nil {
			return err
		}
		if !allowed {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return errors.Join(errOperationWriteDenied, err)
	}
	return nil
}

func (s Store) recordNodeDrainBlocked(ctx context.Context, task mq.Task, w work, step NodeDrainStep) error {
	const reason = "node_drain_dispatch_blocked"
	return s.recordWorkerResult(ctx, task, workerResult{status: "needs_review", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		// 只有明确在传输前拦截，且原租约仍有效，才撤回本次派发登记。
		previous := sql.NullTime{Time: step.ArmedAt, Valid: !step.ArmedAt.IsZero()}
		if err := affectNodeDrainRow(tx.ExecContext(ctx, `UPDATE cmp_node_drain_steps
			SET phase='pending',sends=$3,last_armed_at=$4
			WHERE (operation_id,ordinal,phase,sends,namespace,pod_name,pod_uid,storage_fingerprint)=($1,$2,'armed',$5,$6,$7,$8,$9)`,
			w.ID, step.Ordinal, step.Sends, previous, step.Sends+1, step.Namespace, step.Name, step.UID, step.StorageFingerprint)); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "needs_review", reason, "")
	})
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
