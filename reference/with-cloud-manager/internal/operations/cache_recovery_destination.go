package operations

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func checkCacheRecoveryDestination(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source inventory.MutationTarget, spec provider.CacheRecovery, operationID string, beforeWrite bool) error {
	resolve := inventory.ResolveNetworkObservation
	if beforeWrite {
		resolve = inventory.ResolveNetworkMutation
	}
	target, err := resolve(ctx, tx, actor, account, region, spec.DestinationID, provider.CacheInstance)
	if err != nil {
		return err
	}
	if target.ScopeID != source.ScopeID || target.Provider != provider.HuaweiECS || target.CredentialRevision != source.CredentialRevision ||
		target.OwnershipRevision != spec.DestinationRevision {
		return identity.ErrAccountStale
	}
	name, product, err := inventory.CacheMutationTarget(ctx, tx, target, spec.DestinationID)
	if err != nil {
		return err
	}
	if name != spec.Name || product != provider.HuaweiDCS {
		return identity.ErrAccountStale
	}
	if beforeWrite {
		if err := checkAssetManagement(ctx, tx, target.ScopeID, spec.DestinationID); err != nil {
			return err
		}
	}
	var eligible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT FROM cmp_inventory_objects WHERE (scope_id,external_id)=($1,$2) AND EXISTS (
			SELECT FROM jsonb_array_elements(links) AS link
			WHERE (link->>'kind',link->>'relation',link->>'id')=('network','in_network',$3)))
		AND NOT EXISTS (SELECT FROM cmp_cache_recovery_intents WHERE (destination_scope_id,destination_id)=($1,$2)
			AND destination_consumed AND operation_id<>$4)
		AND ($4='' OR EXISTS (SELECT FROM cmp_cache_rename_reservations
			WHERE (operation_id,scope_id,external_id)=($4,$1,$2)))`,
		target.ScopeID, spec.DestinationID, spec.VPC, operationID).Scan(&eligible)
	if err == nil && !eligible {
		return ErrConflict
	}
	return err
}

func reserveCacheRecoveryDestination(ctx context.Context, tx *sql.Tx, operationID string, scopeID int64, id string) error {
	var reserved string
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_cache_rename_reservations(operation_id,scope_id,external_id)
		VALUES ($1,$2,$3) ON CONFLICT (scope_id,external_id) DO NOTHING RETURNING external_id`,
		operationID, scopeID, id).Scan(&reserved)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	return err
}

func consumeCacheRecoveryDestination(ctx context.Context, tx *sql.Tx, operationID string) error {
	var id string
	err := tx.QueryRowContext(ctx, `UPDATE cmp_cache_recovery_intents SET destination_consumed=true
		WHERE operation_id=$1 AND destination_id<>'' AND NOT destination_consumed RETURNING destination_id`, operationID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	return err
}
