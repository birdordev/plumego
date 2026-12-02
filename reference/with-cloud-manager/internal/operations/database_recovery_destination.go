package operations

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func checkExistingDatabaseRecoveryDestination(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region string,
	source inventory.MutationTarget, spec provider.DatabaseRecovery, beforeWrite bool,
) error {
	resolve := inventory.ResolveNetworkObservation
	if beforeWrite {
		resolve = inventory.ResolveNetworkMutation
	}
	destination, err := resolve(ctx, tx, actor, account, region, spec.DestinationID, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	if destination.ScopeID != source.ScopeID || destination.CredentialRevision != source.CredentialRevision ||
		destination.OwnershipRevision != spec.DestinationRevision {
		return identity.ErrAccountStale
	}
	if beforeWrite {
		if err := checkAssetManagement(ctx, tx, destination.ScopeID, spec.DestinationID); err != nil {
			return err
		}
	}
	var matches bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_inventory_objects AS source JOIN cmp_inventory_objects AS target USING(scope_id)
		WHERE source.scope_id=$1 AND source.external_id=$2 AND target.external_id=$3
		  AND source.database_instance->>'product'=$4 AND target.database_instance->>'product'=$4
		  AND source.database_instance->>'engine'='sqlserver' AND target.database_instance->>'engine'='sqlserver'
		  AND source.database_instance->>'version' IS NOT NULL
		  AND source.database_instance->>'version'=target.database_instance->>'version'
		  AND (source.links->0->>'kind',source.links->0->>'relation')=('network','in_network')
		  AND (target.links->0->>'kind',target.links->0->>'relation')=('network','in_network')
		  AND source.links->0->>'id'<>target.links->0->>'id')`,
		source.ScopeID, spec.SourceID, spec.DestinationID, provider.TencentSQLServer).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return identity.ErrAccountStale
	}
	return nil
}

func checkDatabaseRecoveryDestinationReservation(ctx context.Context, tx *sql.Tx, scopeID int64, operationID, destinationID string) error {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT external_id FROM cmp_database_rename_reservations
		WHERE (scope_id,external_id,operation_id)=($1,$2,$3) FOR SHARE`, scopeID, destinationID, operationID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrAccountStale
	}
	return err
}

func reserveDatabaseRecoveryDestination(ctx context.Context, tx *sql.Tx, scopeID int64, operationID, destinationID string) error {
	var id string
	err := tx.QueryRowContext(ctx, `INSERT INTO cmp_database_rename_reservations(operation_id,scope_id,external_id)
		VALUES ($1,$2,$3) ON CONFLICT (scope_id,external_id) DO NOTHING RETURNING external_id`,
		operationID, scopeID, destinationID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	return err
}
