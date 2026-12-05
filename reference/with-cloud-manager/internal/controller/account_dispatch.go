package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/pgretry"
)

var errDispatchContended = errors.New("inventory dispatch candidate changed or is locked")

const (
	InventoryDispatchEvent     = "inventory_dispatch_claimed"
	WorkloadWatchDispatchEvent = "workload_watch_dispatch_claimed"
)

// DispatchObservation records a committed schedule claim. The timestamps come from the same database.
type DispatchObservation struct {
	Tenant, Account, Provider, Region, Kind string
	ScheduleID, Fence                       int64
	CredentialRevision                      int64
	DueAt, ClaimedAt, ScheduleActivatedAt   time.Time
}

// WithDispatchObserver 设置领取事务提交后的回调。并行执行槽可能同时调用它。
func (s Store) WithDispatchObserver(observe func(DispatchObservation)) Store {
	s.observeDispatch = observe
	return s
}

const dueAccountSchedule = `
	WITH eligible AS MATERIALIZED (
		SELECT a.tenant_id,a.account_id,head.schedule_id,head.next_at,
		       COALESCE(turn.last_turn,0) AS tenant_turn,d.last_claimed_at
		FROM cmp_cloud_accounts AS a
		LEFT JOIN cmp_inventory_account_dispatch AS d USING (tenant_id,account_id)
		LEFT JOIN cmp_inventory_tenant_dispatch AS turn USING (tenant_id)
		CROSS JOIN LATERAL (
			SELECT s.schedule_id,s.next_at FROM cmp_inventory_schedules AS s
			WHERE (s.tenant_id,s.account_id)=(a.tenant_id,a.account_id)
			  AND s.enabled AND s.kind NOT IN ('kubernetes-workload-watch','instance-idle')
			  AND s.next_at<=statement_timestamp() AND (s.lease_until IS NULL OR s.lease_until<=statement_timestamp())
			ORDER BY s.next_at,s.schedule_id LIMIT 1
		) AS head
		WHERE a.mode IN ('read_only','write_enabled')
		  AND a.tenant_id IS DISTINCT FROM $1::text
		  AND (d.lease_until IS NULL OR d.lease_until<=statement_timestamp())
		  AND (d.cooldown_until IS NULL OR d.cooldown_until<=statement_timestamp())
	), picked AS (
		SELECT e.schedule_id,e.tenant_turn
		FROM eligible AS e
		JOIN cmp_tenants AS t USING (tenant_id)
		JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		JOIN cmp_inventory_schedules AS gate USING (schedule_id)
		ORDER BY e.tenant_turn,e.last_claimed_at NULLS FIRST,e.next_at,e.schedule_id
		LIMIT 1 FOR NO KEY UPDATE OF t,a,gate SKIP LOCKED
	)
	SELECT COALESCE((SELECT schedule_id FROM picked),0),COALESCE((SELECT tenant_turn FROM picked),0),
	       EXISTS (SELECT 1 FROM eligible)`

func (s Store) claimAccountSchedule(ctx context.Context, lease time.Duration) (job, error) {
	j, err := s.inventorySlots.claim(ctx, func(excluded sql.NullString) (job, error) {
		return s.claimDueAccountSchedule(ctx, lease, excluded)
	})
	if err == nil {
		s.reportDispatch(j, j.dueAt, j.claimedAt)
	}
	return j, err
}

func (s Store) claimDueAccountSchedule(ctx context.Context, lease time.Duration, excluded sql.NullString) (job, error) {
	for _, delay := range []time.Duration{5 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond} {
		j, err := s.tryAccountSchedule(ctx, lease, excluded)
		if !errors.Is(err, errDispatchContended) {
			return j, err
		}
		// Retry briefly only when a due schedule contends for the claim, avoiding a wait for the next poll while the same tenant still has capacity.
		select {
		case <-ctx.Done():
			return job{}, ctx.Err()
		case <-time.After(delay):
		}
	}
	j, err := s.tryAccountSchedule(ctx, lease, excluded)
	if errors.Is(err, errDispatchContended) {
		return job{}, sql.ErrNoRows
	}
	return j, err
}

func (s Store) tryAccountSchedule(ctx context.Context, lease time.Duration, excluded sql.NullString) (job, error) {
	var j job
	var claim scheduleClaim
	var dueAt, claimedAt time.Time
	var activatedAt sql.NullTime
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		var id, turn int64
		var eligible bool
		if err := tx.QueryRowContext(ctx, dueAccountSchedule, excluded).Scan(&id, &turn, &eligible); err != nil {
			return err
		}
		if id == 0 {
			if eligible {
				return errDispatchContended
			}
			return sql.ErrNoRows
		}
		var err error
		var leased scheduleClaim
		j, err = scanLeasedSchedule(tx.QueryRowContext(ctx, `
			UPDATE cmp_inventory_schedules AS s SET fence=s.fence+1,
				lease_until=clock_timestamp()+$2*interval '1 millisecond'
			FROM cmp_cloud_accounts AS a
			WHERE s.schedule_id=$1 AND (s.tenant_id,s.account_id)=(a.tenant_id,a.account_id)
			  AND a.mode IN ('read_only','write_enabled') AND s.enabled AND s.next_at<=statement_timestamp()
			  AND (s.lease_until IS NULL OR s.lease_until<=statement_timestamp())
			RETURNING s.schedule_id,s.fence,s.tenant_id,s.account_id,s.region,s.kind,s.target_id,
				a.provider,a.credential_ref,a.credential_revision,s.interval_seconds,s.failures,`+verifiedFailureRevision+`,s.xmin::text,s.lease_until`,
			id, lease.Milliseconds()), &leased.version, &leased.expiry)
		if errors.Is(err, sql.ErrNoRows) {
			return errDispatchContended
		}
		if err != nil {
			return err
		}

		// 取得租户和账号锁后重新核对领取顺序、账号租约和冷却窗口。
		// scheduled_at 由告警迁移提供，仅在启用领取日志时读取兼容字段。
		err = tx.QueryRowContext(ctx, `
			WITH leased AS (
				INSERT INTO cmp_inventory_account_dispatch AS d
					(tenant_id,account_id,last_claimed_at,schedule_id,schedule_fence,lease_until)
				SELECT tenant_id,account_id,statement_timestamp(),schedule_id,fence,lease_until
				FROM cmp_inventory_schedules WHERE schedule_id=$1
				ON CONFLICT (tenant_id,account_id) DO UPDATE
				SET last_claimed_at=EXCLUDED.last_claimed_at,schedule_id=EXCLUDED.schedule_id,
					schedule_fence=EXCLUDED.schedule_fence,lease_until=EXCLUDED.lease_until
				WHERE (d.lease_until IS NULL OR d.lease_until<=statement_timestamp())
				  AND (d.cooldown_until IS NULL OR d.cooldown_until<=statement_timestamp())
				RETURNING tenant_id,last_claimed_at
			), turned AS (
				INSERT INTO cmp_inventory_tenant_dispatch AS t (tenant_id,last_turn)
				SELECT tenant_id,nextval('cmp_inventory_dispatch_turn') FROM leased
				ON CONFLICT (tenant_id) DO UPDATE SET last_turn=EXCLUDED.last_turn WHERE t.last_turn=$2
				RETURNING tenant_id
			)
			SELECT s.next_at,l.last_claimed_at,
			       CASE WHEN $3 THEN (to_jsonb(s)->>'scheduled_at')::timestamptz END
			FROM leased AS l JOIN turned USING (tenant_id)
			JOIN cmp_inventory_schedules AS s ON s.schedule_id=$1`, id, turn, s.observeDispatch != nil).Scan(&dueAt, &claimedAt, &activatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return errDispatchContended
		}
		if err != nil {
			return err
		}
		claim = leased
		return nil
	})
	j.accountLimited = true
	if err := s.confirmScheduleClaim(ctx, j, claim, err); err != nil {
		return job{}, err
	}
	j.dueAt, j.claimedAt, j.activatedAt = dueAt, claimedAt, activatedAt.Time
	return j, nil
}

type scheduleClaim struct {
	version string
	expiry  time.Time
}

func (s Store) confirmScheduleClaim(ctx context.Context, j job, claim scheduleClaim, claimErr error) error {
	if claimErr == nil || claim.version == "" || !pgretry.Retryable(claimErr) {
		return claimErr
	}
	var valid bool
	err := pgretry.Retry(ctx, func(ctx context.Context) error {
		// 回滚后另一个副本可取得相同代次。xmin 将领取绑定到本次事务写入的行。
		return s.db.QueryRowContext(ctx, `SELECT NOT pg_is_in_recovery() AND EXISTS (
			SELECT 1 FROM cmp_inventory_schedules AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
			WHERE s.schedule_id=$1 AND s.fence=$2 AND s.xmin::text=$3 AND s.lease_until=$4
			  AND s.enabled AND s.lease_until>clock_timestamp() AND a.credential_revision=$5
			  AND a.mode IN ('read_only','write_enabled')
			  AND (NOT $6 OR EXISTS (
			      SELECT 1 FROM cmp_inventory_account_dispatch AS d
			      WHERE (d.tenant_id,d.account_id,d.schedule_id,d.schedule_fence,d.lease_until)=
			            (s.tenant_id,s.account_id,s.schedule_id,s.fence,s.lease_until)
			  ))
		)`, j.id, j.fence, claim.version, claim.expiry, j.task.CredentialRevision, j.accountLimited).Scan(&valid)
	})
	if err != nil {
		return errors.Join(claimErr, err)
	}
	if !valid {
		return claimErr
	}
	return nil
}

func (s Store) reportDispatch(j job, dueAt, claimedAt time.Time) {
	if s.observeDispatch != nil {
		s.observeDispatch(DispatchObservation{
			Tenant: j.task.Key.Tenant, Account: j.task.Key.Account, Provider: j.task.Provider, Kind: j.task.ScheduleKind,
			Region:     j.task.Key.Region,
			ScheduleID: j.id, Fence: j.fence, DueAt: dueAt.UTC(), ClaimedAt: claimedAt.UTC(),
			CredentialRevision: j.task.CredentialRevision, ScheduleActivatedAt: j.activatedAt.UTC(),
		})
	}
}

func accountCooldown(outcome string, delay time.Duration) time.Duration {
	if outcome == "throttled" {
		return delay
	}
	return 0
}

func releaseAccountDispatch(ctx context.Context, tx *sql.Tx, j job, cooldown time.Duration) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE cmp_inventory_account_dispatch
		SET schedule_id=NULL,schedule_fence=NULL,lease_until=NULL,
			cooldown_until=CASE WHEN $5::bigint>0 THEN GREATEST(cooldown_until,clock_timestamp()+$5*interval '1 millisecond')
			                  ELSE cooldown_until END
		WHERE (tenant_id,account_id,schedule_id,schedule_fence)=($1,$2,$3,$4)`,
		j.task.Key.Tenant, j.task.Key.Account, j.id, j.fence, cooldown.Milliseconds())
	return err
}
