package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

const WorkloadOperationCooldownMigration = "0302_workload_operation_cooldown"

var errWorkloadDeferred = errors.New("workload operation deferred by cluster cooldown")

func (s Store) deferThrottledWorkload(ctx context.Context, task mq.Task, w work, failure error) (bool, error) {
	if failure == nil || (w.Action != scaleWorkload && w.Action != restartWorkload && w.Action != setCronJobSuspension) {
		return false, nil
	}
	var remote *provider.Failure
	if !errors.As(failure, &remote) || remote.Kind != provider.Throttled {
		return false, nil
	}
	delay := min(max(remote.RetryAfter, 15*time.Second), 24*time.Hour)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountingTimeout)
	defer cancel()
	err := pgretry.Retry(cleanup, func(ctx context.Context) error {
		return s.withLease(ctx, task, func(tx *sql.Tx) error {
			retryAt, err := recordWorkloadCooldown(ctx, tx, w, delay)
			if err != nil {
				return err
			}
			if w.Status == "applying" {
				if err := writeTransition(ctx, tx, w.ID, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
					return err
				}
			}
			return deferOperation(ctx, tx, task, retryAt)
		})
	})
	if err == nil {
		err = errWorkloadDeferred
	}
	return true, err
}

func recordWorkloadCooldown(ctx context.Context, tx *sql.Tx, w work, delay time.Duration) (time.Time, error) {
	var retryAt time.Time
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_workload_operation_cooldowns (scope_id,external_id,retry_at)
		SELECT o.scope_id,o.external_id,clock_timestamp()+$9::bigint*interval '1 millisecond'
		FROM cmp_instance_operations AS o JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE (o.tenant_id,o.operation_id,o.status,o.action)=($1,$2,$3,$4)
		  AND a.mode IN ('read_only','write_enabled')
		  AND (a.provider,a.credential_ref,a.credential_revision,a.remote_identity)=($5,$6,$7,$8)
		FOR SHARE OF a FOR UPDATE OF o
		ON CONFLICT (scope_id,external_id) DO UPDATE
		SET retry_at=GREATEST(cmp_workload_operation_cooldowns.retry_at,EXCLUDED.retry_at)
		RETURNING retry_at`, w.actor.Tenant, w.ID, w.Status, w.Action, w.binding.Provider,
		w.binding.CredentialRef, w.binding.Revision, w.binding.RemoteIdentity, delay.Milliseconds()).Scan(&retryAt)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, mq.ErrLeaseLost
	}
	return retryAt, err
}
