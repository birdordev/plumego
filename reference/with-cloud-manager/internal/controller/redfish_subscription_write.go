package controller

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

var ErrRedfishSubscriptionFrozen = errors.New("event subscription requires a new verification after operation recovery")

// ChangeRedfishEventSubscription 以账号代次与登记版本限制订阅派发及回执提交。
func (s Store) ChangeRedfishEventSubscription(ctx context.Context, target RedfishSubscriptionTarget, token, deliveryToken string,
	binding identity.CloudAccountBinding, startedAt time.Time, before, after RedfishSubscriptionState) (RedfishSubscriptionState, error) {
	if !validRedfishSubscriptionChange(before, after) {
		return RedfishSubscriptionState{}, identity.ErrAccountInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		current, actor, err := authorizeRedfishSubscription(ctx, tx, target, token, identity.Manage, true)
		if err != nil {
			return err
		}
		if current != binding {
			return identity.ErrAccountStale
		}
		if after.Phase == RedfishSubscriptionCreating || after.Phase == RedfishSubscriptionDeleting {
			if current.Mode != "write_enabled" {
				return identity.ErrForbidden
			}
			var allowed bool
			if err := tx.QueryRowContext(ctx, `SELECT cmp_operation_recovery_allows($1,true)`, startedAt).Scan(&allowed); err != nil {
				return err
			}
			if !allowed {
				return ErrRedfishSubscriptionFrozen
			}
		}
		if after.Phase == RedfishSubscriptionCreating {
			if _, _, err := authorizeInventoryEvent(ctx, tx, deliveryToken, target.Scope, target.Account); err != nil {
				return err
			}
			if _, err := lockInventoryEventSchedule(ctx, tx, actor.Tenant, target.Account, target.Site, provider.BareMetal); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return identity.ErrAccountConflict
				}
				return err
			}
		}
		stored, err := readRedfishSubscription(ctx, tx, target, current, true)
		if err != nil {
			return err
		}
		if stored != before {
			return identity.ErrAccountStale
		}
		if err := writeRedfishSubscription(ctx, tx, target, current, before.Revision, &after); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
			(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
			VALUES ($1,$2,'account','redfish-event-subscription',$3,'redfish-event-subscription',$3,$4,$5,$6,$7,statement_timestamp())`,
			target.Scope.Tenant, target.Scope.Project, target.Account, target.Site, actor.Principal, after.Phase, after.Revision)
		return err
	})
	if err != nil {
		return RedfishSubscriptionState{}, err
	}
	return after, nil
}

func writeRedfishSubscription(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget, binding identity.CloudAccountBinding,
	previous int64, after *RedfishSubscriptionState) error {
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_redfish_event_subscriptions
		(tenant_id,account_id,project_id,remote_identity,destination_sha256,status,member_path,revision)
		VALUES ($1,$2,$3,$4,$5,$6,$7,1)
		ON CONFLICT (tenant_id,account_id) DO UPDATE
		SET project_id=EXCLUDED.project_id,remote_identity=EXCLUDED.remote_identity,destination_sha256=EXCLUDED.destination_sha256,
			status=EXCLUDED.status,member_path=EXCLUDED.member_path,revision=cmp_redfish_event_subscriptions.revision+1,
			updated_at=statement_timestamp()
		WHERE cmp_redfish_event_subscriptions.revision=$8 RETURNING revision`,
		target.Scope.Tenant, target.Account, target.Scope.Project, binding.RemoteIdentity, subscriptionDestinationHash(target.Destination), after.Phase, after.Member, previous).
		Scan(&after.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountStale
	}
	return err
}
