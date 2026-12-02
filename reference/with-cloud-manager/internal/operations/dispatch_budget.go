package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
)

const DispatchBudgetMigration = "0177_operation_dispatch_budgets"

var errDispatchDeferred = errors.New("operation dispatch deferred by budget")

// takeDispatchBudget locks matching budgets in a consistent order inside the operation
// dispatch transaction. Budgets only advance when dispatch is allowed; when blocked it
// returns the most restrictive matching next_at so the caller defers the task to that
// moment instead of immediately re-queuing into a hot loop.
func takeDispatchBudget(ctx context.Context, tx *sql.Tx, w work) (retryAt time.Time, allowed bool, err error) {
	if !publicCloudProvider(w.binding.Provider) || w.Action == scaleWorkload || w.Action == restartWorkload {
		return time.Time{}, true, nil
	}
	// The negative-infinity initial value for new rules is only used in database comparison; approved dispatch carries no retry time.
	var blocked sql.NullTime
	err = tx.QueryRowContext(ctx, `WITH matched AS MATERIALIZED (
		SELECT tenant_id,account_id,region,action,next_at FROM cmp_operation_dispatch_budgets
		WHERE provider=$1 AND tenant_id IN ('',$2) AND account_id IN ('',$3)
		  AND region IN ('*',$4) AND action IN ('',$5)
		ORDER BY tenant_id,account_id,region,action FOR UPDATE
	), decision AS MATERIALIZED (
		SELECT max(next_at) AS retry_at,clock_timestamp() AS now FROM matched
	), consumed AS (
		UPDATE cmp_operation_dispatch_budgets AS b
		SET next_at=d.now+b.min_interval_ms*interval '1 millisecond'
		FROM matched AS m CROSS JOIN decision AS d
		WHERE b.provider=$1 AND (b.tenant_id,b.account_id,b.region,b.action)=(m.tenant_id,m.account_id,m.region,m.action)
		  AND d.retry_at<=d.now
	)
	SELECT COALESCE(retry_at<=now,true),CASE WHEN retry_at>now THEN retry_at END FROM decision`,
		w.binding.Provider, w.actor.Tenant, w.Account, w.Region, w.Action).Scan(&allowed, &blocked)
	if err != nil {
		return time.Time{}, false, err
	}
	return blocked.Time, allowed, nil
}

func deferOperation(ctx context.Context, tx *sql.Tx, task mq.Task, retryAt time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE cmp_operation_tasks
		SET status='queued',attempts=attempts-1,available_at=GREATEST(available_at,$4::timestamptz),
			lease_owner=NULL,lease_until=NULL,updated_at=clock_timestamp()
		WHERE (id,tenant_id,lease_owner)=($1,$2,$3) AND status='leased'
		  AND attempts>0 AND lease_until>clock_timestamp()`, task.ID, task.TenantID, task.LeaseOwner,
		sql.NullTime{Time: retryAt, Valid: !retryAt.IsZero()})
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return mq.ErrLeaseLost
	}
	return nil
}
