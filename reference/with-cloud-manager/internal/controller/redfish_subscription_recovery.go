package controller

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgstandby"
)

const redfishSubscriptionRecoveryAudit = "redfish-event-subscription-recovery"

type RedfishSubscriptionRecovery struct {
	Revision int64
	Evidence string
}

func (r RedfishSubscriptionRecovery) Valid() bool {
	if r.Revision < 1 || len(r.Evidence) != 64 {
		return false
	}
	digest, err := hex.DecodeString(r.Evidence)
	return err == nil && hex.EncodeToString(digest) == r.Evidence
}

func (s Store) RequestRedfishSubscriptionRecovery(ctx context.Context, target RedfishSubscriptionTarget, token string, input RedfishSubscriptionRecovery) error {
	if !input.Valid() {
		return identity.ErrAccountInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		if err := pgstandby.RequirePrimary(ctx, tx); err != nil {
			return err
		}
		binding, actor, err := authorizeRedfishSubscription(ctx, tx, target, token, identity.Manage, true)
		if err != nil {
			return err
		}
		state, err := readRedfishSubscription(ctx, tx, target, binding, true)
		if err != nil {
			return err
		}
		if err := checkRedfishSubscriptionRecoveryReady(ctx, tx, target, binding, state, input); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO cmp_redfish_subscription_recoveries AS r
			(tenant_id,account_id,project_id,subscription_revision,credential_revision,from_status,evidence_sha256,requested_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (tenant_id,account_id,subscription_revision) DO UPDATE
			SET credential_revision=EXCLUDED.credential_revision,evidence_sha256=EXCLUDED.evidence_sha256,
			    requested_by=EXCLUDED.requested_by,requested_at=statement_timestamp()
			WHERE r.reviewed_at IS NULL AND (r.credential_revision,r.evidence_sha256,r.requested_by)
			    IS DISTINCT FROM (EXCLUDED.credential_revision,EXCLUDED.evidence_sha256,EXCLUDED.requested_by)`,
			actor.Tenant, target.Account, actor.Project, input.Revision, binding.Revision, state.Phase, input.Evidence, actor.Principal)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		return recordRedfishSubscriptionRecoveryAudit(ctx, tx, actor, target, input.Revision, "requested", input.Evidence)
	})
}

func checkRedfishSubscriptionRecoveryReady(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget,
	binding identity.CloudAccountBinding, state RedfishSubscriptionState, input RedfishSubscriptionRecovery) error {
	if state.Revision != input.Revision {
		return identity.ErrAccountStale
	}
	if state.Phase != RedfishSubscriptionCreating && state.Phase != RedfishSubscriptionDeleting {
		return identity.ErrAccountConflict
	}
	var ready bool
	if err := tx.QueryRowContext(ctx, `SELECT s.updated_at<=clock_timestamp()-interval '1 minute' AND EXISTS (
			SELECT 1 FROM cmp_cloud_account_events AS e
			WHERE (e.tenant_id,e.account_id,e.project_id)=(s.tenant_id,s.account_id,s.project_id)
			  AND e.action='rotate' AND e.revision>s.dispatch_credential_revision AND e.revision<=$3
		) FROM cmp_redfish_event_subscriptions AS s
		WHERE (s.tenant_id,s.account_id)=($1,$2)`, target.Scope.Tenant, target.Account, binding.Revision).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return identity.ErrAccountConflict
	}
	return nil
}

// ReadRedfishSubscriptionReview 在访问 BMC 前核验申请、审批权限及已提交的回执。
func (s Store) ReadRedfishSubscriptionReview(ctx context.Context, target RedfishSubscriptionTarget, token string,
	input RedfishSubscriptionRecovery) (identity.CloudAccountBinding, RedfishSubscriptionState, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var binding identity.CloudAccountBinding
	var state RedfishSubscriptionState
	var settled bool
	err := dbutil.WithTransaction(ctx, s.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		var err error
		binding, _, state, settled, err = readRedfishSubscriptionReview(ctx, tx, target, token, input, false)
		return err
	})
	return binding, state, settled, err
}

func (s Store) FinishRedfishSubscriptionRecovery(ctx context.Context, target RedfishSubscriptionTarget, token string,
	input RedfishSubscriptionRecovery, observedBinding identity.CloudAccountBinding, observedState RedfishSubscriptionState) (RedfishSubscriptionState, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var result RedfishSubscriptionState
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		binding, actor, current, settled, err := readRedfishSubscriptionReview(ctx, tx, target, token, input, true)
		if err != nil {
			return err
		}
		if binding != observedBinding {
			return identity.ErrAccountStale
		}
		if settled {
			result = current
			return nil
		}
		if current != observedState {
			return identity.ErrAccountStale
		}
		result = redfishSubscriptionRecoveryResult(current)
		if err := writeRedfishSubscription(ctx, tx, target, binding, current.Revision, &result); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_redfish_subscription_recoveries
			SET reviewed_by=$4,reviewed_at=statement_timestamp()
			WHERE (tenant_id,account_id,subscription_revision)=($1,$2,$3)`, actor.Tenant, target.Account, current.Revision, actor.Principal); err != nil {
			return err
		}
		return recordRedfishSubscriptionRecoveryAudit(ctx, tx, actor, target, result.Revision, "settled", input.Evidence)
	})
	return result, err
}

func readRedfishSubscriptionReview(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget, token string,
	input RedfishSubscriptionRecovery, lock bool) (binding identity.CloudAccountBinding, actor identity.Scope, state RedfishSubscriptionState, settled bool, err error) {
	if !input.Valid() {
		err = identity.ErrAccountInvalid
		return
	}
	if err = pgstandby.RequirePrimary(ctx, tx); err != nil {
		return
	}
	binding, actor, err = authorizeRedfishSubscription(ctx, tx, target, token, identity.Approve, lock)
	if err != nil {
		return
	}
	state, err = readRedfishSubscription(ctx, tx, target, binding, lock)
	if err != nil {
		return
	}
	settled, err = checkRedfishSubscriptionReview(ctx, tx, target, binding, actor, state, input)
	return
}

func checkRedfishSubscriptionReview(ctx context.Context, tx *sql.Tx, target RedfishSubscriptionTarget,
	binding identity.CloudAccountBinding, actor identity.Scope, state RedfishSubscriptionState, input RedfishSubscriptionRecovery) (bool, error) {
	var requester, evidence string
	var reviewer sql.NullString
	var revision int64
	var from RedfishSubscriptionPhase
	err := tx.QueryRowContext(ctx, `SELECT r.requested_by,r.reviewed_by,r.evidence_sha256,r.credential_revision,r.from_status
		FROM cmp_redfish_subscription_recoveries AS r JOIN cmp_redfish_event_subscriptions AS s USING (tenant_id,account_id)
		WHERE (r.tenant_id,r.project_id,r.account_id,r.subscription_revision,s.destination_sha256)=($1,$2,$3,$4,$5)`,
		actor.Tenant, actor.Project, target.Account, input.Revision, subscriptionDestinationHash(target.Destination)).
		Scan(&requester, &reviewer, &evidence, &revision, &from)
	if errors.Is(err, sql.ErrNoRows) {
		return false, identity.ErrAccountConflict
	}
	if err != nil {
		return false, err
	}
	if requester == actor.Principal || reviewer.Valid && reviewer.String != actor.Principal {
		return false, identity.ErrForbidden
	}
	if revision != binding.Revision || evidence != input.Evidence {
		return false, identity.ErrAccountStale
	}
	if reviewer.Valid {
		if state.Revision-1 != input.Revision || state.Phase != redfishSubscriptionRecoveryResult(RedfishSubscriptionState{Phase: from}).Phase {
			return false, identity.ErrAccountStale
		}
		return true, nil
	}
	if _, err := identity.NewStore(tx).AuthorizeProject(ctx, identity.Scope{
		Tenant: actor.Tenant, Project: actor.Project, Principal: requester,
	}, identity.Manage); err != nil {
		return false, err
	}
	if state.Phase != from {
		return false, identity.ErrAccountStale
	}
	return false, checkRedfishSubscriptionRecoveryReady(ctx, tx, target, binding, state, input)
}

func redfishSubscriptionRecoveryResult(state RedfishSubscriptionState) RedfishSubscriptionState {
	if state.Phase == RedfishSubscriptionDeleting {
		return RedfishSubscriptionState{Phase: RedfishSubscriptionActive, Member: state.Member}
	}
	return RedfishSubscriptionState{Phase: RedfishSubscriptionAbsent}
}

func recordRedfishSubscriptionRecoveryAudit(ctx context.Context, tx *sql.Tx, actor identity.Scope, target RedfishSubscriptionTarget,
	revision int64, transition, evidence string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'account',$3,$4,'redfish-event-subscription',$4,$5,$6,$7,$8,statement_timestamp())`,
		actor.Tenant, actor.Project, redfishSubscriptionRecoveryAudit, target.Account, target.Site, actor.Principal, transition+"/"+evidence, revision)
	return err
}
