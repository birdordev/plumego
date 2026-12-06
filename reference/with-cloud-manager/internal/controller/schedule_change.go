package controller

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func (s Store) RegisterSchedule(ctx context.Context, token string, scope identity.Scope, account string, input RegisterSchedule) (Schedule, error) {
	if !input.valid() {
		return Schedule{}, identity.ErrAccountInvalid
	}
	var item Schedule
	err := s.scheduleAccount(ctx, token, scope, account, true, func(tx *sql.Tx, actor identity.Scope, binding scheduleAccountBinding) error {
		if *input.Enabled && !binding.readable() {
			return identity.ErrAccountConflict
		}
		if !supportsScheduleScope(binding, input.Kind, input.Region, input.TargetID) {
			return identity.ErrAccountInvalid
		}
		if input.Kind == BucketPublicAccessBlockScheduleKind && !provider.SupportsBucketPublicAccessBlock(binding.provider) {
			return identity.ErrAccountInvalid
		}
		if err := checkScheduleTarget(ctx, tx, actor, account, input.Region, input.TargetID, input.Kind); err != nil {
			return err
		}
		var err error
		item, err = scanSchedule(tx.QueryRowContext(ctx, `INSERT INTO cmp_inventory_schedules
			(tenant_id,account_id,region,kind,interval_seconds,enabled,target_id,alert_on_finding) VALUES ($1,$2,$3,$4,$5,$6,$7,COALESCE($8::boolean,false))
			ON CONFLICT (tenant_id,account_id,region,kind,target_id) DO NOTHING RETURNING `+scheduleFields,
			actor.Tenant, account, input.Region, input.Kind, input.Interval, *input.Enabled, input.TargetID, input.AlertOnFinding), binding.credentialRevision)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrAccountConflict
		}
		if err != nil {
			return err
		}
		return auditScheduleUpdate(ctx, tx, actor, account, "inventory-schedule-register", item, item.AlertOnFinding)
	})
	return item, err
}

func (s Store) ChangeSchedule(ctx context.Context, token string, scope identity.Scope, account string, id, revision int64,
	input ChangeSchedule) (Schedule, error) {
	if !input.valid() || (input.RunNow && !*input.Enabled) {
		return Schedule{}, identity.ErrAccountInvalid
	}
	var item Schedule
	err := s.scheduleAccount(ctx, token, scope, account, true, func(tx *sql.Tx, actor identity.Scope, binding scheduleAccountBinding) error {
		var err error
		item, err = scanSchedule(tx.QueryRowContext(ctx, "SELECT "+scheduleFields+`
			FROM cmp_inventory_schedules WHERE (tenant_id,account_id,schedule_id)=($1,$2,$3) AND `+manageableSchedule+`
			FOR UPDATE`, actor.Tenant, account, id), binding.credentialRevision)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		if item.Revision != revision {
			return identity.ErrAccountStale
		}
		if item.Kind == IdleScheduleKind && !validIdleScheduleInterval(input.Interval) {
			return identity.ErrAccountInvalid
		}
		if *input.Enabled && !binding.readable() {
			return identity.ErrAccountConflict
		}
		if *input.Enabled {
			if !supportsScheduleScope(binding, item.Kind, item.Region, item.TargetID) {
				return identity.ErrAccountInvalid
			}
			if err := checkScheduleTarget(ctx, tx, actor, account, item.Region, item.TargetID, item.Kind); err != nil {
				return err
			}
		}
		alertOnFinding := item.AlertOnFinding
		if input.AlertOnFinding != nil {
			alertOnFinding = *input.AlertOnFinding
		}
		if alertOnFinding && !supportsScheduleFindingAlert(item.Kind) {
			return identity.ErrAccountInvalid
		}
		alertChanged := alertOnFinding != item.AlertOnFinding
		if input.Interval == item.Interval && *input.Enabled == item.Enabled && !input.RunNow && !alertChanged {
			return nil
		}
		item, err = scanSchedule(tx.QueryRowContext(ctx, `UPDATE cmp_inventory_schedules
			SET interval_seconds=$2,enabled=$3,alert_on_finding=$4,config_revision=config_revision+1,fence=fence+1,lease_until=NULL,
				event_refresh_pending=event_refresh_pending AND $3,
				next_at=CASE WHEN $3 THEN statement_timestamp() ELSE next_at END,
				scheduled_at=CASE WHEN $3 AND NOT enabled THEN statement_timestamp() ELSE scheduled_at END,
				failures=CASE WHEN $3 AND NOT enabled THEN 0 ELSE failures END,
				last_verified_failure_at=CASE WHEN NOT ($3 AND NOT enabled) THEN last_verified_failure_at END,
				last_verified_failure_revision=CASE WHEN NOT ($3 AND NOT enabled) THEN last_verified_failure_revision END
			WHERE schedule_id=$1 RETURNING `+scheduleFields, id, input.Interval, *input.Enabled, alertOnFinding), binding.credentialRevision)
		if err != nil {
			return err
		}
		action := "inventory-schedule-update"
		if input.RunNow {
			action = "inventory-schedule-run-now"
		}
		return auditScheduleUpdate(ctx, tx, actor, account, action, item, alertChanged)
	})
	return item, err
}

func auditScheduleUpdate(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, action string, item Schedule, alertChanged bool) error {
	if err := recordScheduleChange(ctx, tx, actor, account, action, item); err != nil || !alertChanged {
		return err
	}
	alertAction := "inventory-schedule-alert-disable"
	if item.AlertOnFinding {
		alertAction = "inventory-schedule-alert-enable"
	}
	return recordScheduleChange(ctx, tx, actor, account, alertAction, item)
}

func recordScheduleChange(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, action string, item Schedule) error {
	state := "disabled"
	if item.Enabled {
		state = "enabled"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'account',$3,$4,$5,$6,$7,$8,$9,$10,statement_timestamp())`,
		actor.Tenant, actor.Project, action, item.ID, item.Kind, account, item.Region, actor.Principal, state, item.Revision)
	return err
}
