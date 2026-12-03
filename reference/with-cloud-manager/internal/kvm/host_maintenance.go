package kvm

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/identity"
)

type HostMaintenance struct {
	Revision          int64      `json:"host_revision"`
	Generation        int64      `json:"host_generation"`
	Draining          bool       `json:"draining"`
	FenceState        string     `json:"fence_state"`
	CheckedAt         time.Time  `json:"checked_at"`
	EmptyInventoryAt  *time.Time `json:"empty_inventory_at,omitempty"`
	ActiveVMs         int64      `json:"active_vms"`
	OpenPlacements    int64      `json:"open_placements"`
	LiveMigrations    int64      `json:"live_migrations"`
	ColdMigrations    int64      `json:"cold_migrations"`
	EvacuationCleanup int64      `json:"evacuation_cleanup"`
	VolumeCleanups    int64      `json:"volume_cleanups"`
	Ready             bool       `json:"ready"`
	ActiveMaintenance string     `json:"active_maintenance_id,omitempty"`
}

const hostMaintenanceSQL = `SELECT h.revision,h.generation,h.draining,h.fence_state,statement_timestamp(),
	CASE WHEN h.empty_inventory_sequence=h.sequence AND h.empty_inventory_revision=h.revision
	  AND h.reported_at>statement_timestamp()-$5::int*interval '1 second'
	  AND EXISTS (SELECT 1 FROM cmp_principals AS p JOIN cmp_memberships AS m USING (tenant_id,principal_id)
		WHERE (p.tenant_id,m.project_id,p.principal_id)=($1,$2,h.agent_id) AND p.kind='service'
		  AND p.active AND m.active AND m.role='viewer') THEN h.reported_at END,
	placements.active_vms,placements.open_placements,
	(SELECT count(*)` + liveMigrationHostWork + `),
	(SELECT count(*) FROM cmp_kvm_cold_migrations AS cold WHERE (cold.tenant_id,cold.project_id,cold.site_id)=($1,$2,$3)
	  AND cold.status='pending' AND (cold.source_host=$4 OR cold.target_host=$4)),
	(SELECT count(*)` + pendingEvacuationCleanup + `),
	(SELECT count(*) FROM cmp_kvm_volume_cleanups WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4)
	  AND status IN ('pending','approved','dispatched')),
	(SELECT maintenance_id FROM cmp_kvm_host_maintenance_windows WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4)
	  AND finished_at IS NULL)
FROM cmp_kvm_hosts AS h
CROSS JOIN LATERAL (
	SELECT count(v.vm_id) FILTER (WHERE v.state NOT IN ('rejected','retired')) AS active_vms,
	  count(*) FILTER (WHERE p.consumed_at IS NULL AND p.expires_at>statement_timestamp()) AS open_placements
	FROM cmp_kvm_placements AS p LEFT JOIN cmp_kvm_vms AS v USING (placement_id)
	WHERE (p.tenant_id,p.project_id,p.site_id,p.host_id)=($1,$2,$3,$4)
	  AND p.released_at IS NULL AND p.expired_at IS NULL
) AS placements
WHERE (h.tenant_id,h.project_id,h.site_id,h.host_id)=($1,$2,$3,$4)`

func (s Store) ReadHostMaintenance(ctx context.Context, token string, scope identity.Scope, site, host string) (HostMaintenance, error) {
	if !identifier.MatchString(host) {
		return HostMaintenance{}, ErrInvalid
	}
	var result HostMaintenance
	err := s.inProject(ctx, token, scope, site, identity.View, true, func(tx *sql.Tx, actor identity.Scope, _ identity.Membership) error {
		var err error
		result, err = readHostMaintenance(ctx, tx, actor, site, host)
		return err
	})
	return result, err
}

func readHostMaintenance(ctx context.Context, tx *sql.Tx, actor identity.Scope, site, host string) (HostMaintenance, error) {
	var result HostMaintenance
	var activeID sql.NullString
	row := tx.QueryRowContext(ctx, hostMaintenanceSQL, actor.Tenant, actor.Project, site, host, reportFreshnessSeconds)
	if err := row.Scan(&result.Revision, &result.Generation, &result.Draining, &result.FenceState, &result.CheckedAt,
		&result.EmptyInventoryAt, &result.ActiveVMs, &result.OpenPlacements, &result.LiveMigrations, &result.ColdMigrations,
		&result.EvacuationCleanup, &result.VolumeCleanups, &activeID); err != nil {
		return HostMaintenance{}, hiddenMissing(err)
	}
	if activeID.Valid {
		result.ActiveMaintenance = activeID.String
	}
	result.Ready = result.Draining && result.FenceState == "" && result.EmptyInventoryAt != nil && result.ActiveVMs == 0 &&
		result.OpenPlacements == 0 && result.LiveMigrations == 0 && result.ColdMigrations == 0 &&
		result.EvacuationCleanup == 0 && result.VolumeCleanups == 0
	return result, nil
}
