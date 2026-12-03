package inventory

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
)

func lockBareMetalCustody(ctx context.Context, tx *sql.Tx, system string) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('cmp-bare-metal:'||$1,0))`, system)
	return err
}

func CheckBareMetalIdle(ctx context.Context, tx *sql.Tx, system string) error {
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_instance_operations
		WHERE resource_kind='bare-metal' AND external_id=$1
		  AND status IN ('awaiting_approval','queued','applying','observing','needs_review'))
		OR EXISTS (SELECT 1 FROM cmp_bare_metal_deployments AS d JOIN cmp_instance_operations AS b ON b.operation_id=d.boot_operation
			WHERE d.system_id=$1 AND d.result IS NULL AND d.expires_at>statement_timestamp() AND b.status<>'failed')`, system).Scan(&active)
	if err != nil {
		return err
	}
	if active {
		return identity.ErrAccountConflict
	}
	return nil
}

func CheckBareMetalOffline(ctx context.Context, tx *sql.Tx, scopeID, credential int64, system string, after *time.Time) error {
	var confirmed bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cmp_inventory_objects AS o
		JOIN cmp_inventory_scopes AS s USING(scope_id)
		JOIN cmp_cloud_accounts AS a USING(tenant_id,account_id)
		JOIN cmp_bare_metal_scan_proofs AS proof ON (proof.scope_id,proof.generation)=(s.scope_id,s.generation)
		WHERE (o.scope_id,o.external_id)=($1,$2) AND s.credential_revision=$3
		  AND a.credential_revision=$3 AND a.mode IN ('read_only','write_enabled')
		  AND NOT s.running AND s.completed_credential_revision=$3 AND proof.completed_at=s.completed_at
		  AND o.seen_generation=s.generation AND o.power_observation_source='inventory_snapshot'
		  AND o.removed_at IS NULL AND o.missing_generation IS NULL AND o.status='off'
		  AND o.observed_at>statement_timestamp()-interval '10 minutes'
		  AND o.observed_at BETWEEN proof.started_at AND proof.completed_at
		  AND ($4::timestamptz IS NULL OR proof.started_at>$4))`, scopeID, system, credential, after).Scan(&confirmed)
	if err == nil && !confirmed {
		return identity.ErrAccountConflict
	}
	return err
}

func LatestBareMetalBoot(ctx context.Context, tx *sql.Tx, system string) (int64, error) {
	var event int64
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(e.event_id),0)
		FROM cmp_instance_operations AS b JOIN cmp_instance_operation_events AS e USING(operation_id)
		WHERE b.resource_kind='bare-metal' AND b.action='power-on-bare-metal'
		  AND b.external_id=$1 AND e.status IN ('applying','succeeded')`, system).Scan(&event)
	return event, err
}

// BareMetalOfflineInterrupted reports whether a later observation broke the off-state evidence.
func BareMetalOfflineInterrupted(ctx context.Context, tx *sql.Tx, scopeID int64, system string, since time.Time) (bool, error) {
	var interrupted bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(bare_metal_offline_interrupted_at>=$3,false)
		FROM cmp_inventory_objects WHERE (scope_id,external_id)=($1,$2)`, scopeID, system, since).Scan(&interrupted)
	return interrupted, err
}

func checkBareMetalTransfer(ctx context.Context, tx *sql.Tx, actor identity.Scope, scopeID, credentialRevision, revision int64, input OwnershipTransfer) (string, error) {
	// TransferOwnership 已锁定账号行，账号变更与共享授权更新不能越过本次校验。
	store := identity.NewStore(tx)
	if _, err := store.AuthorizeAccount(ctx, actor, input.Account, identity.View); err != nil {
		return "", err
	}
	target := actor
	target.Project = input.TargetProject
	if _, err := store.AuthorizeAccount(ctx, target, input.Account, identity.View); err != nil {
		if errors.Is(err, identity.ErrForbidden) {
			return "", identity.ErrAccountConflict
		}
		return "", err
	}
	system := input.AssetID
	if err := lockBareMetalCustody(ctx, tx, system); err != nil {
		return "", err
	}
	if err := CheckBareMetalIdle(ctx, tx, system); err != nil {
		return "", err
	}
	if err := CheckBareMetalOffline(ctx, tx, scopeID, credentialRevision, system, nil); err != nil {
		return "", err
	}
	var id, state string
	var usable bool
	var event int64
	var verifiedAt *time.Time
	err := tx.QueryRowContext(ctx, `SELECT reclaim_id,state,COALESCE(verified_boot_event,0),verified_at,
		(tenant_id,project_id,scope_id,ownership_revision,credential_revision)=($2,$3,$4,$5,$6)
		FROM cmp_bare_metal_reclaims
		WHERE system_id=$1 AND state IN ('requested','approved','claimed','verified')`,
		system, actor.Tenant, actor.Project, scopeID, revision, credentialRevision).
		Scan(&id, &state, &event, &verifiedAt, &usable)
	if errors.Is(err, sql.ErrNoRows) {
		event, err := LatestBareMetalBoot(ctx, tx, system)
		if err == nil && event != 0 {
			return "", identity.ErrAccountConflict
		}
		return "", err
	}
	if err != nil {
		return "", err
	}
	if state != "verified" || !usable || verifiedAt == nil {
		return "", identity.ErrAccountConflict
	}
	interrupted, err := BareMetalOfflineInterrupted(ctx, tx, scopeID, system, *verifiedAt)
	if err != nil {
		return "", err
	}
	if interrupted {
		return "", identity.ErrAccountConflict
	}
	latest, err := LatestBareMetalBoot(ctx, tx, system)
	if err != nil {
		return "", err
	}
	if latest != event {
		return "", identity.ErrAccountConflict
	}
	return id, nil
}

func consumeBareMetalReclaim(ctx context.Context, tx *sql.Tx, actor identity.Scope, id string, revision int64, input OwnershipTransfer) error {
	var previousRevision int64
	err := tx.QueryRowContext(ctx, `UPDATE cmp_bare_metal_reclaims SET state='consumed',consumed_at=statement_timestamp(),
		consumed_ownership_revision=$2 WHERE reclaim_id=$1 AND state='verified' RETURNING ownership_revision`, id, revision).Scan(&previousRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountConflict
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,region,actor_id,outcome,revision,occurred_at)
		VALUES ($1,$2,'operation','bare_metal_reclaim_consumed',$3,'bare-metal',$4,$5,$6,'consumed',$7,statement_timestamp())`,
		actor.Tenant, actor.Project, id, input.Account, input.Region, actor.Principal, previousRevision)
	return err
}
