package controller

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/sitebudget"
)

const (
	RedfishEventSubscriptionsMigration   = "0330_redfish_event_subscriptions"
	RedfishSubscriptionGuardsMigration   = "0331_redfish_subscription_guards"
	RedfishSubscriptionRecoveryMigration = "0332_redfish_subscription_recovery"
)

type RedfishSubscriptionPhase string

const (
	RedfishSubscriptionAbsent   RedfishSubscriptionPhase = "absent"
	RedfishSubscriptionCreating RedfishSubscriptionPhase = "creating"
	RedfishSubscriptionActive   RedfishSubscriptionPhase = "active"
	RedfishSubscriptionDeleting RedfishSubscriptionPhase = "deleting"
)

type RedfishSubscriptionTarget struct {
	Scope       identity.Scope
	Account     string
	Site        string
	Destination string
}

type RedfishSubscriptionState struct {
	Phase    RedfishSubscriptionPhase
	Member   string
	Revision int64
}

func (s Store) ReadRedfishEventSubscription(ctx context.Context, target RedfishSubscriptionTarget, token string) (identity.CloudAccountBinding, RedfishSubscriptionState, time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var binding identity.CloudAccountBinding
	var state RedfishSubscriptionState
	var startedAt time.Time
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		var err error
		binding, _, err = authorizeRedfishSubscription(ctx, tx, target, token, identity.Manage, false)
		if err != nil {
			return err
		}
		state, err = readRedfishSubscription(ctx, tx, target, binding, false)
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, "SELECT transaction_timestamp()").Scan(&startedAt)
	})
	return binding, state, startedAt, err
}

func (s Store) RedfishSubscriptionReadGuard(target RedfishSubscriptionTarget, token string, binding identity.CloudAccountBinding, permission identity.Permission) func(context.Context, bool) error {
	scope := sitebudget.Scope{Provider: provider.Redfish, Tenant: target.Scope.Tenant, Account: target.Account, Region: target.Site, RemoteIdentity: binding.RemoteIdentity}
	return sitebudget.ReadGuard(s.db, scope, func(ctx context.Context, tx *sql.Tx) error {
		current, _, err := authorizeRedfishSubscription(ctx, tx, target, token, permission, false)
		if err == nil && current != binding {
			return identity.ErrAccountStale
		}
		return err
	})
}

func authorizeRedfishSubscription(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget, token string, permission identity.Permission, lock bool) (identity.CloudAccountBinding, identity.Scope, error) {
	store := identity.NewStore(tx)
	actor, err := store.AuthenticateService(ctx, token)
	if err != nil {
		return identity.CloudAccountBinding{}, identity.Scope{}, err
	}
	if actor.Tenant != target.Scope.Tenant {
		return identity.CloudAccountBinding{}, identity.Scope{}, identity.ErrForbidden
	}
	actor.Project = target.Scope.Project
	if _, err := store.AuthorizeProject(ctx, actor, permission); err != nil {
		return identity.CloudAccountBinding{}, actor, err
	}
	bound, err := readScheduleAccount(ctx, tx, actor, target.Account, lock)
	if err != nil {
		return identity.CloudAccountBinding{}, actor, err
	}
	if !bound.readable() || bound.provider != provider.Redfish || !supportsScheduleScope(bound, provider.BareMetal, target.Site, "") {
		return identity.CloudAccountBinding{}, actor, identity.ErrForbidden
	}
	binding, err := store.CloudAccountBinding(ctx, actor.Tenant, target.Account)
	if err == nil && (binding.Revision != bound.credentialRevision || binding.RemoteIdentity != bound.remoteIdentity || binding.Mode != bound.mode) {
		err = identity.ErrAccountStale
	}
	return binding, actor, err
}

func readRedfishSubscription(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget, binding identity.CloudAccountBinding,
	lock bool) (RedfishSubscriptionState, error) {
	var state RedfishSubscriptionState
	var project, remote, digest string
	query := `SELECT status,member_path,revision,project_id,remote_identity,destination_sha256
		FROM cmp_redfish_event_subscriptions WHERE (tenant_id,account_id)=($1,$2)`
	if lock {
		query += " FOR UPDATE"
	}
	err := tx.QueryRowContext(ctx, query, target.Scope.Tenant, target.Account).Scan(&state.Phase, &state.Member, &state.Revision, &project, &remote, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return RedfishSubscriptionState{Phase: RedfishSubscriptionAbsent}, nil
	}
	if err == nil && state.Phase != RedfishSubscriptionAbsent &&
		(project != target.Scope.Project || remote != binding.RemoteIdentity || digest != subscriptionDestinationHash(target.Destination)) {
		return RedfishSubscriptionState{}, identity.ErrAccountConflict
	}
	return state, err
}

func subscriptionDestinationHash(destination string) string {
	digest := sha256.Sum256([]byte(destination))
	return hex.EncodeToString(digest[:])
}

func validRedfishSubscriptionChange(before, after RedfishSubscriptionState) bool {
	hasMember := after.Member != ""
	if hasMember && (!strings.HasPrefix(after.Member, "/redfish/v1/") || len(after.Member) > 2048) {
		return false
	}
	switch before.Phase {
	case RedfishSubscriptionAbsent:
		return after.Phase == RedfishSubscriptionCreating && !hasMember
	case RedfishSubscriptionCreating:
		return (after.Phase == RedfishSubscriptionActive && hasMember) || (after.Phase == RedfishSubscriptionAbsent && !hasMember)
	case RedfishSubscriptionActive:
		return after.Phase == RedfishSubscriptionDeleting && hasMember && after.Member == before.Member
	case RedfishSubscriptionDeleting:
		return (after.Phase == RedfishSubscriptionAbsent && !hasMember) ||
			(after.Phase == RedfishSubscriptionActive && hasMember && after.Member == before.Member)
	default:
		return false
	}
}
