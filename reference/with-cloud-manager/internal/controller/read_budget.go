package controller

import (
	"context"
	"database/sql"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
)

const ReadBudgetMigration = "0178_inventory_read_budgets"
const HybridReadBudgetMigration = "0303_hybrid_inventory_read_budgets"
const SiteReadBudgetMigration = "0304_site_inventory_read_budgets"
const KubernetesSiteReadBudgetMigration = "0325_kubernetes_site_read_budgets"

// ReserveReadRequest consumes all matching budget lanes for one vendor request while the
// current plan lease is held and the account is still valid.
func (s Store) ReserveReadRequest(ctx context.Context, task Task, identityCheck bool) (time.Time, time.Duration, error) {
	apiClass := "inventory"
	if identityCheck {
		apiClass = "identity"
	}
	var active bool
	var retryAt sql.NullTime
	var waitMillis int64
	err := s.db.QueryRowContext(ctx, `WITH authorized AS MATERIALIZED (
		SELECT s.lease_until,a.remote_identity FROM cmp_inventory_schedules AS s
		JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE (s.schedule_id,s.fence,s.tenant_id,s.account_id,s.region,s.kind,s.target_id)=($1,$2,$3,$4,$5,$6,$7)
		  AND s.enabled AND s.lease_until>clock_timestamp() AND a.mode IN ('read_only','write_enabled') AND a.remote_identity<>''
		  AND (a.provider,a.credential_ref,a.credential_revision)=($8,$9,$10)
		FOR SHARE OF s,a
	), matched AS MATERIALIZED (
		SELECT tenant_id,account_id,region,schedule_kind,next_at FROM cmp_inventory_read_budgets
		WHERE provider=$8 AND api_class=$11 AND tenant_id IN ('',$3) AND account_id IN ('',$4)
		  AND region IN ('*',$5) AND schedule_kind IN ('',$6) AND EXISTS (SELECT 1 FROM authorized)
		ORDER BY tenant_id,account_id,region,schedule_kind FOR UPDATE
	), decision AS MATERIALIZED (
		SELECT * FROM cmp_reserve_cloud_read($8,$3,$4,(SELECT remote_identity FROM authorized),$5,
			CASE WHEN $11='identity' THEN 'identity' ELSE 'control-read' END,
			(SELECT lease_until FROM authorized),GREATEST((SELECT max(next_at) FROM matched),
				(SELECT c.cooldown_until FROM cmp_idle_read_cooldowns AS c JOIN authorized USING (remote_identity)
				 WHERE $6='instance-idle' AND c.provider=$8)))
	), consumed AS (
		UPDATE cmp_inventory_read_budgets AS b
		SET next_at=d.checked_at+b.min_interval_ms*interval '1 millisecond'
		FROM matched AS m CROSS JOIN decision AS d
		WHERE (b.provider,b.api_class)=($8,$11)
		  AND (b.tenant_id,b.account_id,b.region,b.schedule_kind)=(m.tenant_id,m.account_id,m.region,m.schedule_kind)
		  AND d.lease_valid AND d.retry_at IS NULL
	)
	SELECT lease_valid,retry_at,coalesce(ceil(extract(epoch FROM retry_at-checked_at)*1000)::bigint,0)
	FROM decision`,
		task.Lease.ID, task.Lease.Fence, task.Key.Tenant, task.Key.Account, task.Key.Region, task.ScheduleKind, task.TargetID,
		task.Provider, task.CredentialRef, task.CredentialRevision, apiClass).Scan(&active, &retryAt, &waitMillis)
	if err == nil && !active {
		err = ErrStale
	}
	return retryAt.Time, time.Duration(waitMillis) * time.Millisecond, err
}

func (s Store) deferReadBudget(ctx context.Context, j job, retryAt time.Time) error {
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `WITH locked AS MATERIALIZED (
			SELECT schedule_id,lease_until FROM cmp_inventory_schedules
			WHERE schedule_id=$1 AND fence=$2 AND enabled AND lease_until>clock_timestamp()
			  AND (tenant_id,account_id)=($4,$5)
			  AND EXISTS (SELECT 1 FROM cmp_cloud_accounts WHERE (tenant_id,account_id,credential_revision)=($4,$5,$6)
			      AND mode IN ('read_only','write_enabled') FOR SHARE)
			FOR UPDATE
		)
		UPDATE cmp_inventory_schedules AS s SET next_at=GREATEST(s.next_at,$3),lease_until=NULL
		FROM locked WHERE s.schedule_id=locked.schedule_id AND locked.lease_until>clock_timestamp()`,
			j.id, j.fence, retryAt, j.task.Key.Tenant, j.task.Key.Account, j.task.CredentialRevision)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 1 {
			return ErrStale
		}
		if j.accountLimited {
			return releaseAccountDispatch(ctx, tx, j, 0)
		}
		return nil
	})
}
