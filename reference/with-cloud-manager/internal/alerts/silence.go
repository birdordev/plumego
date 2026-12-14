package alerts

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const SilenceMigration = "0429_project_alert_silence"

func (s Store) SilenceNotifications(ctx context.Context, token string, scope identity.Scope, id string, revision, seconds int64) (Alert, error) {
	var alert Alert
	if !alertID.MatchString(id) || revision < 1 || seconds < 0 || seconds > 7*24*60*60 {
		return alert, ErrInvalid
	}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectAdmin(ctx, tx, token, scope)
		if err != nil {
			return err
		}
		err = scanAlert(tx.QueryRowContext(ctx, `UPDATE cmp_project_alerts
			SET notification_silenced_until=CASE WHEN $5::integer=0 THEN NULL
				ELSE clock_timestamp()+make_interval(secs=>$5::integer) END, revision=revision+1
			WHERE (tenant_id,project_id,alert_id,revision)=($1,$2,$3::uuid,$4)
			  AND (resolved_at IS NULL OR $5::integer=0)
			RETURNING `+alertFields, actor.Tenant, actor.Project, id, revision, seconds), &alert)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrStale
		}
		if err != nil {
			return err
		}
		action := "notification_silenced"
		if seconds == 0 {
			action = "notification_resumed"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,revision,occurred_at)
			VALUES ($1,$2,'alert',$3,$4,$5,$6,$7,'accepted',$8,clock_timestamp())`,
			actor.Tenant, actor.Project, action, id, alert.ResourceKind, alert.Account, actor.Principal, alert.Revision); err != nil {
			return err
		}
		return readBudgetScope(ctx, tx, actor, &alert)
	})
	return alert, err
}
