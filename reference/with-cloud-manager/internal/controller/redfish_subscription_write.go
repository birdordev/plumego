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
	err := s.withRedfishSubscriptionWrite(ctx, target, token, binding, func(ctx context.Context, tx *sql.Tx, actor identity.Scope) error {
		if after.Phase == RedfishSubscriptionCreating || after.Phase == RedfishSubscriptionDeleting {
			if err := checkRedfishSubscriptionDispatch(ctx, tx, target, deliveryToken, binding, startedAt, after.Phase); err != nil {
				return err
			}
		}
		stored, err := readRedfishSubscription(ctx, tx, target, binding, true)
		if err != nil {
			return err
		}
		if stored != before {
			return identity.ErrAccountStale
		}
		if err := writeRedfishSubscription(ctx, tx, target, binding, before.Revision, &after); err != nil {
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

// AuthorizeRedfishSubscriptionDispatch 在 BMC 写入前复核已提交的订阅登记。
func (s Store) AuthorizeRedfishSubscriptionDispatch(ctx context.Context, target RedfishSubscriptionTarget, token, deliveryToken string,
	binding identity.CloudAccountBinding, startedAt time.Time, armed RedfishSubscriptionState) error {
	if armed.Revision < 1 || (armed.Phase != RedfishSubscriptionCreating && armed.Phase != RedfishSubscriptionDeleting) {
		return identity.ErrAccountInvalid
	}
	return s.withRedfishSubscriptionWrite(ctx, target, token, binding, func(ctx context.Context, tx *sql.Tx, _ identity.Scope) error {
		if err := checkRedfishSubscriptionDispatch(ctx, tx, target, deliveryToken, binding, startedAt, armed.Phase); err != nil {
			return err
		}
		stored, err := readRedfishSubscription(ctx, tx, target, binding, true)
		if err != nil {
			return err
		}
		if stored != armed {
			return identity.ErrAccountStale
		}
		return nil
	})
}

func (s Store) withRedfishSubscriptionWrite(ctx context.Context, target RedfishSubscriptionTarget, token string, binding identity.CloudAccountBinding,
	write func(context.Context, *sql.Tx, identity.Scope) error) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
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
		return write(ctx, tx, actor)
	})
}

func checkRedfishSubscriptionDispatch(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget, deliveryToken string,
	binding identity.CloudAccountBinding, startedAt time.Time, phase RedfishSubscriptionPhase) error {
	if binding.Mode != "write_enabled" {
		return identity.ErrForbidden
	}
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT cmp_operation_recovery_allows($1,true)`, startedAt).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return ErrRedfishSubscriptionFrozen
	}
	if phase != RedfishSubscriptionCreating {
		return nil
	}
	if _, _, err := authorizeInventoryEvent(ctx, tx, deliveryToken, target.Scope, target.Account); err != nil {
		return err
	}
	_, err := lockInventoryEventSchedule(ctx, tx, target.Scope.Tenant, target.Account, target.Site, provider.BareMetal)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountConflict
	}
	return err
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
