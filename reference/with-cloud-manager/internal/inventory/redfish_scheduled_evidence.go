package inventory

import (
	"context"
	"database/sql"
)

const RedfishScheduledScanEvidenceMigration = "0333_redfish_scheduled_scan_evidence"

func recordRedfishScheduledScan(ctx context.Context, tx *sql.Tx, scopeID int64, lease ScheduleLease) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_redfish_scheduled_scan_evidence AS recorded
		(scope_id,schedule_id,schedule_fence,generation,credential_revision,started_at,completed_at)
		SELECT s.scope_id,$2,$3,s.generation,s.completed_credential_revision,proof.started_at,proof.completed_at
		FROM cmp_inventory_scopes AS s JOIN cmp_cloud_accounts AS a USING(tenant_id,account_id)
		JOIN cmp_bare_metal_scan_proofs AS proof ON (proof.scope_id,proof.generation)=(s.scope_id,s.generation)
		WHERE s.scope_id=$1 AND a.provider='redfish' AND proof.completed_at=s.completed_at AND proof.started_at<=proof.completed_at
		ON CONFLICT (scope_id) DO UPDATE
		SET schedule_id=EXCLUDED.schedule_id,schedule_fence=EXCLUDED.schedule_fence,generation=EXCLUDED.generation,
		    credential_revision=EXCLUDED.credential_revision,started_at=EXCLUDED.started_at,completed_at=EXCLUDED.completed_at
		WHERE recorded.generation<EXCLUDED.generation`, scopeID, lease.ID, lease.Fence)
	return err
}
