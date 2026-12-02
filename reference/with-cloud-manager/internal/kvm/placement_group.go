package kvm

import (
	"context"
	"database/sql"
	"slices"

	"with-cloud-manager/internal/identity"
)

const (
	placementAffinity     = "affinity"
	placementAntiAffinity = "anti-affinity"
)

type PlacementGroup struct {
	ID     string `json:"id"`
	Policy string `json:"policy"`
}

func (g *PlacementGroup) valid() bool {
	return g == nil || (identifier.MatchString(g.ID) && (g.Policy == placementAffinity || g.Policy == placementAntiAffinity))
}

func (g PlacementGroup) optional() *PlacementGroup {
	if g.ID == "" {
		return nil
	}
	return &g
}

const placementGroupKey = `(tenant_id,project_id,site_id,group_id)=($1,$2,$3,$4)`
const placementGroupMembers = `(p.tenant_id,p.project_id,p.site_id,p.placement_group_id)=($1,$2,$3,$4)
	AND p.released_at IS NULL AND p.expired_at IS NULL`

func ensurePlacementGroup(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, group *PlacementGroup) error {
	if group == nil {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_kvm_placement_groups(tenant_id,project_id,site_id,group_id,policy)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (tenant_id,project_id,site_id,group_id) DO NOTHING`,
		actor.Tenant, actor.Project, site, group.ID, group.Policy)
	return err
}

type placementGroupConstraints struct {
	requiredHost    string
	excludedDomains []string
	blocked         bool
}

func (g placementGroupConstraints) allows(host Host) bool {
	return !g.blocked && (g.requiredHost == "" || g.requiredHost == host.ID) &&
		!slices.Contains(g.excludedDomains, host.FailureDomain)
}

func lockPlacementGroupDefinition(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, group PlacementGroup) error {
	var policy string
	err := tx.QueryRowContext(ctx, `SELECT policy FROM cmp_kvm_placement_groups WHERE `+placementGroupKey+` FOR UPDATE`,
		actor.Tenant, actor.Project, site, group.ID).Scan(&policy)
	if err != nil {
		return err
	}
	if policy != group.Policy {
		return ErrConflict
	}
	return nil
}

func lockPlacementGroup(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, group PlacementGroup, moving string) (placementGroupConstraints, error) {
	var constraints placementGroupConstraints
	if group.ID == "" {
		return constraints, nil
	}
	if err := lockPlacementGroupDefinition(ctx, tx, actor, site, group); err != nil {
		return constraints, err
	}
	// Reclaim expired holds before making their locations available again. A hold
	// locked by a concurrent bind remains occupied until that transaction settles.
	if _, err := tx.ExecContext(ctx, `WITH expired AS (
		SELECT p.placement_id FROM cmp_kvm_placements AS p WHERE `+placementGroupMembers+`
		  AND p.consumed_at IS NULL AND p.expires_at<=statement_timestamp() FOR UPDATE OF p SKIP LOCKED
	) UPDATE cmp_kvm_placements AS p SET expired_at=statement_timestamp()
		FROM expired WHERE p.placement_id=expired.placement_id`, actor.Tenant, actor.Project, site, group.ID); err != nil {
		return constraints, err
	}
	return readPlacementGroupConstraints(ctx, tx, actor, site, group, moving, false)
}

func readPlacementGroupConstraints(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string,
	group PlacementGroup, moving string, preview bool,
) (placementGroupConstraints, error) {
	var constraints placementGroupConstraints
	if group.ID == "" {
		return constraints, nil
	}
	rows, err := tx.QueryContext(ctx, `WITH members AS (
		SELECT p.placement_id,p.host_id FROM cmp_kvm_placements AS p WHERE `+placementGroupMembers+` AND p.placement_id<>$5
		  AND (NOT $6::boolean OR p.consumed_at IS NOT NULL OR p.expires_at>statement_timestamp())
	), occupied AS (
		SELECT host_id FROM members
		UNION
		SELECT m.target_host FROM members JOIN cmp_kvm_live_migrations AS m USING (placement_id)
		WHERE (m.tenant_id,m.project_id,m.site_id)=($1,$2,$3) AND m.status IN ('approved','dispatched','source_departed')
	)
	SELECT h.host_id,h.failure_domain FROM occupied JOIN cmp_kvm_hosts AS h USING (host_id)
	WHERE (h.tenant_id,h.project_id,h.site_id)=($1,$2,$3)`, actor.Tenant, actor.Project, site, group.ID, moving, preview)
	if err != nil {
		return constraints, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var host, domain string
		if err := rows.Scan(&host, &domain); err != nil {
			return constraints, err
		}
		if group.Policy == placementAntiAffinity {
			constraints.excludedDomains = append(constraints.excludedDomains, domain)
		} else if constraints.requiredHost != "" && constraints.requiredHost != host {
			constraints.blocked = true
		} else {
			constraints.requiredHost = host
		}
	}
	return constraints, rows.Err()
}
