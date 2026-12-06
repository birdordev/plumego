package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/provider"
	"with-cloud-manager/migrations"
)

const bareMetalAlertEvidence = `WITH evidence AS MATERIALIZED (
	SELECT s.scope_id::text||'/'||o.external_id AS subject_id,o.external_id AS asset_id,s.account_id,s.region,
		CASE WHEN a.mode IN ('read_only','write_enabled')
			AND s.credential_revision=a.credential_revision AND s.completed_credential_revision=a.credential_revision
			AND NOT s.running AND o.seen_generation=s.generation AND o.missing_generation IS NULL AND o.status<>'absent'
			AND o.power_observation_source='inventory_snapshot' AND o.observed_at BETWEEN proof.started_at AND proof.completed_at
			AND proof.completed_at=s.completed_at AND proof.started_at>=schedule.scheduled_at
			AND proof.completed_at BETWEEN transaction_timestamp()-make_interval(secs=>GREATEST(3*schedule.interval_seconds,$3))
				AND transaction_timestamp()
			THEN o.bare_metal_details END AS details
	FROM cmp_inventory_schedules AS schedule
	JOIN cmp_inventory_scopes AS s USING (tenant_id,account_id,region,kind)
	JOIN cmp_cloud_accounts AS a USING (tenant_id,account_id)
	JOIN cmp_inventory_objects AS o USING (scope_id)
	LEFT JOIN cmp_bare_metal_scan_proofs AS proof ON (proof.scope_id,proof.generation)=(s.scope_id,s.generation)` +
	directInventoryOwnershipJoins + `
	WHERE s.tenant_id=$1 AND a.provider='redfish' AND a.mode NOT IN ('suspended','revoked') AND s.kind='bare-metal'
		AND schedule.enabled AND schedule.target_id='' AND o.removed_at IS NULL
		AND (` + projectedOwner + `)=$2 AND (` + ownershipSource + `)<>'pending' AND (` + projectCanReadAccount + `)
)`

func EvaluateBareMetalHealthAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	_, err := tx.ExecContext(ctx, bareMetalAlertEvidence+migrations.BareMetalHealthAlerts(), tenant, project,
		DefaultFreshnessWindow, provider.MaxBareMetalDrives, provider.MaxBareMetalChassis, provider.MaxBareMetalChassisComponents,
		provider.MaxBareMetalMemorySlots, provider.MaxBareMetalProcessorMembers)
	return err
}
