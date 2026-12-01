package inventory

import (
	"context"
	"database/sql"
)

func activeVolumeWrites(ctx context.Context, tx *sql.Tx, tenant string, target AssetManagementTarget, scopeID int64) (bool, error) {
	const active = "('awaiting_approval','queued','applying','observing','needs_review')"
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM cmp_instance_operations AS op
		WHERE op.status IN `+active+` AND (op.volume_scope_id,op.volume_id)=($1,$2))
		OR EXISTS (SELECT 1 FROM cmp_instance_operations AS op
			WHERE op.status IN `+active+` AND (op.scope_id,op.external_id)=($1,$2)
			AND op.action IN ('resize-volume','release-volume'))
		OR EXISTS (SELECT 1 FROM cmp_network_intents AS intent JOIN cmp_instance_operations AS op USING(operation_id)
			WHERE (intent.parent_scope_id,intent.parent_id)=($1,$2) AND op.action IN ('create-snapshot','rollback-snapshot') AND op.status IN `+active+`)
		OR EXISTS (SELECT 1 FROM cmp_instance_retirement_reservations AS reservation JOIN cmp_instance_operations AS op USING(operation_id)
			WHERE (reservation.disk_scope,reservation.disk_id)=($1,$2) AND op.status IN `+active+`)
		OR EXISTS (SELECT 1 FROM cmp_instance_deletion_preservation AS plan JOIN cmp_instance_operations AS op USING(operation_id)
			WHERE (op.tenant_id,op.account_id,op.region)=($3,$4,$5) AND op.action='delete'
			AND op.status IN `+active+` AND plan.disk_ids ? $2)`,
		scopeID, target.ID, tenant, target.Account, target.Region).Scan(&busy)
	return busy, err
}
