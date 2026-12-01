package inventory

import (
	"context"
	"database/sql"
)

const activeAssetWriteStatuses = "('awaiting_approval','queued','applying','observing','needs_review')"

func activeNetworkWrites(ctx context.Context, tx *sql.Tx, scopeID int64, id string) (bool, error) {
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_instance_operations AS op WHERE (op.scope_id,op.external_id)=($1,$2) AND op.status IN `+activeAssetWriteStatuses+`)
		OR EXISTS (SELECT 1 FROM cmp_network_intents AS intent JOIN cmp_instance_operations AS op USING(operation_id)
			WHERE (intent.parent_scope_id,intent.parent_id)=($1,$2) AND op.status IN `+activeAssetWriteStatuses+`
			AND op.action IN ('create-subnet','create-security-group','create-security-group-rule','revoke-security-group-rule'))
		OR EXISTS (SELECT 1 FROM cmp_network_deletion_intents AS intent JOIN cmp_instance_operations AS op USING(operation_id)
			WHERE (intent.parent_scope_id,intent.parent_id)=($1,$2) AND op.status IN `+activeAssetWriteStatuses+`)`,
		scopeID, id).Scan(&busy)
	return busy, err
}
