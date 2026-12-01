package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const IdleScheduleKind = "instance-idle"
const IdleReadCooldownMigration = "0241_idle_read_cooldowns"

const minIdleScheduleInterval = 3600
const maxIdleScheduleInterval = 86400

func validIdleScheduleInterval(seconds int) bool {
	return seconds >= minIdleScheduleInterval && seconds <= maxIdleScheduleInterval
}

func (s Store) claimIdleAnalysis(ctx context.Context, lease time.Duration) (job, error) {
	var j job
	var claim scheduleClaim
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		var err error
		var leased scheduleClaim
		j, err = scanLeasedSchedule(tx.QueryRowContext(ctx, `WITH due AS (
			SELECT s.schedule_id,a.provider,a.credential_ref,a.credential_revision
			FROM cmp_inventory_schedules AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
			WHERE s.enabled AND s.next_at<=statement_timestamp() AND (s.lease_until IS NULL OR s.lease_until<=statement_timestamp())
			  AND a.mode IN ('read_only','write_enabled') AND s.kind='instance-idle'
			  AND NOT EXISTS (SELECT 1 FROM cmp_idle_read_cooldowns AS c
			      WHERE (c.provider,c.remote_identity)=(a.provider,a.remote_identity) AND c.cooldown_until>statement_timestamp())
			ORDER BY s.next_at,s.schedule_id LIMIT 1 FOR UPDATE OF s SKIP LOCKED
		)
		UPDATE cmp_inventory_schedules AS s
		SET fence=s.fence+1,lease_until=clock_timestamp()+$1*interval '1 millisecond'
		FROM due WHERE s.schedule_id=due.schedule_id
		RETURNING s.schedule_id,s.fence,s.tenant_id,s.account_id,s.region,s.kind,s.target_id,
			due.provider,due.credential_ref,due.credential_revision,s.interval_seconds,s.failures,`+verifiedFailureRevision+`,s.xmin::text,s.lease_until`,
			lease.Milliseconds()), &leased.version, &leased.expiry)
		if err == nil {
			claim = leased
		}
		return err
	})
	if err := s.confirmScheduleClaim(ctx, j, claim, err); err != nil {
		return job{}, err
	}
	return j, nil
}

func recordIdleReadCooldown(ctx context.Context, tx *sql.Tx, j job, cooldown time.Duration) error {
	_, err := tx.ExecContext(ctx, `WITH locked AS MATERIALIZED (
		SELECT a.provider,a.remote_identity,s.lease_until
		FROM cmp_inventory_schedules AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		WHERE (s.schedule_id,s.fence,s.tenant_id,s.account_id)=($1,$2,$3,$4)
		  AND s.enabled AND s.kind='instance-idle' AND s.lease_until>clock_timestamp()
		  AND a.credential_revision=$5 AND a.mode IN ('read_only','write_enabled') AND a.remote_identity<>''
		FOR UPDATE OF s FOR SHARE OF a
	)
	INSERT INTO cmp_idle_read_cooldowns AS current(provider,remote_identity,cooldown_until)
	SELECT provider,remote_identity,clock_timestamp()+$6*interval '1 millisecond'
	FROM locked WHERE lease_until>clock_timestamp()
	ON CONFLICT (provider,remote_identity) DO UPDATE SET cooldown_until=GREATEST(current.cooldown_until,EXCLUDED.cooldown_until)
	WHERE (SELECT lease_until FROM locked)>clock_timestamp()`,
		j.id, j.fence, j.task.Key.Tenant, j.task.Key.Account, j.task.CredentialRevision, cooldown.Milliseconds())
	return err
}

func (s Store) ConfigureIdle(ctx context.Context, key inventory.Key, target string, interval time.Duration) error {
	if !scheduleTargetID.MatchString(target) || key.Kind != provider.Instance || key.Tenant == "" || key.Account == "" || key.Region == "" {
		return errors.New("invalid idle schedule scope")
	}
	if interval == 0 {
		_, err := s.db.ExecContext(ctx, `UPDATE cmp_inventory_schedules
			SET enabled=false,lease_until=NULL,fence=fence+1,config_revision=config_revision+1
			WHERE (tenant_id,account_id,region,kind,target_id)=($1,$2,$3,'instance-idle',$4) AND enabled`,
			key.Tenant, key.Account, key.Region, target)
		return err
	}
	if interval < minIdleScheduleInterval*time.Second || interval > maxIdleScheduleInterval*time.Second || interval%time.Second != 0 {
		return errors.New("idle schedule interval must be whole seconds between one and twenty-four hours")
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO cmp_inventory_schedules AS schedule
		(tenant_id,account_id,region,kind,target_id,interval_seconds)
		SELECT s.tenant_id,s.account_id,s.region,'instance-idle',o.external_id,$5
		FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
		JOIN cmp_inventory_objects AS o USING (scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=($1,$2,$3,'instance',$4)
		  AND a.provider IN ('tencent-cvm','alibaba-ecs','huawei-ecs') AND a.mode IN ('read_only','write_enabled')
		  AND o.removed_at IS NULL
		ON CONFLICT(tenant_id,account_id,region,kind,target_id) DO UPDATE
		SET interval_seconds=EXCLUDED.interval_seconds,enabled=true,
			config_revision=schedule.config_revision+CASE
				WHEN schedule.enabled AND schedule.interval_seconds=EXCLUDED.interval_seconds THEN 0 ELSE 1 END,
			next_at=CASE WHEN schedule.enabled THEN schedule.next_at ELSE clock_timestamp() END,
			lease_until=CASE WHEN schedule.enabled THEN schedule.lease_until END`,
		key.Tenant, key.Account, key.Region, target, interval/time.Second)
	if err != nil {
		return err
	}
	written, err := res.RowsAffected()
	if err == nil && written != 1 {
		return inventory.ErrUnavailable
	}
	return err
}
