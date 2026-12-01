package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/provider"
)

func activeArtifactWrites(ctx context.Context, tx *sql.Tx, tenant string, target AssetManagementTarget, scopeID int64) (bool, error) {
	const direct = `SELECT EXISTS (SELECT 1 FROM cmp_instance_operations
		WHERE (scope_id,external_id)=($1,$2) AND status IN ` + activeAssetWriteStatuses + `) OR EXISTS (`
	var busy bool
	if target.Kind == provider.Snapshot {
		err := tx.QueryRowContext(ctx, direct+`SELECT 1 FROM cmp_inventory_scopes AS volume
			JOIN cmp_network_intents AS intent ON intent.parent_scope_id=volume.scope_id
			JOIN cmp_instance_operations AS op USING(operation_id)
			WHERE (volume.tenant_id,volume.account_id,volume.region,volume.kind)=($3,$4,$5,'volume')
			  AND (intent.restore_snapshot_scope_id,intent.restore_snapshot_id)=($1,$2)
			  AND op.action='restore-snapshot' AND op.status IN `+activeAssetWriteStatuses+`)`,
			scopeID, target.ID, tenant, target.Account, target.Region).Scan(&busy)
		return busy, err
	}
	err := tx.QueryRowContext(ctx, direct+`SELECT 1 FROM cmp_image_copy_reservations AS reservation
		JOIN cmp_instance_operations AS op USING(operation_id)
		WHERE (reservation.scope_id,reservation.image_id)=($1,$2) AND op.status IN `+activeAssetWriteStatuses+`)`, scopeID, target.ID).Scan(&busy)
	return busy, err
}
