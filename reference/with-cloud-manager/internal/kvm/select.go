package kvm

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"with-cloud-manager/internal/identity"
)

func selectHost(ctx context.Context, tx *sql.Tx, actor identity.Scope, site string, request PlacementInput,
	group placementGroupConstraints, verifiedImage string, skipLocked bool,
) (Host, error) {
	if group.blocked {
		return Host{}, ErrNoCapacity
	}
	var after string
	for {
		host, err := nextHost(ctx, tx, actor, site, after, request, group, verifiedImage, skipLocked)
		if errors.Is(err, sql.ErrNoRows) {
			if verifiedImage != "" {
				return Host{}, ErrNoVerifiedTarget
			}
			return Host{}, ErrNoCapacity
		}
		if err != nil {
			return Host{}, err
		}
		// After taking the host lock, re-read reservations with a fresh read-committed statement so records committed while waiting are included.
		after = host.ID
		if verifiedImage != "" {
			if err := requireVerifiedHostImage(ctx, tx, actor, host, verifiedImage); err != nil {
				if errors.Is(err, ErrNoVerifiedTarget) {
					continue
				}
				return Host{}, err
			}
		}
		if err := checkAgent(ctx, tx, actor, host.Agent); err != nil {
			if errors.Is(err, identity.ErrForbidden) {
				continue
			}
			return Host{}, err
		}
		ok, err := fitsCurrentCapacity(ctx, tx, actor, host, request.Capacity)
		if err != nil {
			return Host{}, err
		}
		if ok {
			return host, nil
		}
	}
}

func nextHost(ctx context.Context, tx *sql.Tx, actor identity.Scope, site, after string, request PlacementInput,
	group placementGroupConstraints, verifiedImage string, skipLocked bool,
) (Host, error) {
	query := "SELECT " + hostColumns + ` FROM cmp_kvm_hosts AS h
		WHERE (h.tenant_id,h.project_id,h.site_id)=($1,$2,$3) AND h.host_id>$4 AND NOT h.draining
		  AND h.fence_state=''
		  AND h.reported_at>clock_timestamp()-$5*interval '1 second'
		  AND h.networks ? $6 AND ($7='' OR h.storage_pool=$7)
		  AND ($8='' OR h.host_id=$8) AND ($9='' OR h.failure_domain=$9) AND h.failure_domain<>$10
		  AND ($11='' OR h.gpu_model=$11) AND h.vcpu>=$12 AND h.memory_mib>=$13 AND h.disk_mib>=$14 AND h.gpu>=$15
		  AND COALESCE(h.shared_storage_pool_id,'')=$16
		  AND ($17='' OR h.host_id=$17) AND h.failure_domain<>ALL(string_to_array($18,','))
		  AND EXISTS (SELECT 1 FROM cmp_principals AS p JOIN cmp_memberships AS m USING (tenant_id,principal_id)
			WHERE (p.tenant_id,m.project_id,p.principal_id)=(h.tenant_id,h.project_id,h.agent_id)
			AND p.kind='service' AND p.active AND m.active AND m.role='viewer')
	`
	args := []any{actor.Tenant, actor.Project, site, after, reportFreshnessSeconds,
		request.Network, request.StoragePool, request.RequiredHost, request.FailureDomain, request.ExcludedFailureDomain,
		request.GPUModel, request.VCPU, request.MemoryMiB, request.DiskMiB, request.GPU, request.SharedStoragePool,
		group.requiredHost, strings.Join(group.excludedDomains, ",")}
	if verifiedImage != "" {
		query += ` AND EXISTS (SELECT 1 FROM cmp_kvm_host_images AS cache
			WHERE (cache.tenant_id,cache.project_id,cache.site_id,cache.host_id,cache.image_id)=(h.tenant_id,h.project_id,h.site_id,h.host_id,$19)
			  AND (cache.host_generation,cache.agent_id)=(h.generation,h.agent_id) AND ` + hostImageAvailable + `)`
		args = append(args, verifiedImage)
	}
	query += " ORDER BY h.host_id LIMIT 1 FOR UPDATE OF h"
	if skipLocked {
		query += " SKIP LOCKED"
	}
	return scanHost(tx.QueryRowContext(ctx, query, args...))
}

func fitsCurrentCapacity(ctx context.Context, tx *sql.Tx, actor identity.Scope, host Host, requested Capacity) (bool, error) {
	// Persistently retire expired records before reallocating capacity so a database clock rollback cannot revive old reservations.
	if _, err := tx.ExecContext(ctx, `WITH expired AS (SELECT placement_id FROM cmp_kvm_placements
		WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4)
		  AND released_at IS NULL AND expired_at IS NULL AND consumed_at IS NULL AND expires_at<=statement_timestamp()
		FOR UPDATE SKIP LOCKED)
		UPDATE cmp_kvm_placements AS p SET expired_at=statement_timestamp() FROM expired WHERE p.placement_id=expired.placement_id`,
		actor.Tenant, actor.Project, host.Site, host.ID); err != nil {
		return false, err
	}
	var used Capacity
	var fresh bool
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(vcpu),0),COALESCE(sum(memory_mib),0),COALESCE(sum(disk_mib),0),
		COALESCE(sum(gpu),0),$5::timestamptz>statement_timestamp()-$6*interval '1 second'
		FROM cmp_kvm_placements
		WHERE (tenant_id,project_id,site_id,host_id)=($1,$2,$3,$4)
		  AND released_at IS NULL AND expired_at IS NULL`,
		actor.Tenant, actor.Project, host.Site, host.ID, host.ReportedAt, reportFreshnessSeconds).
		Scan(&used.VCPU, &used.MemoryMiB, &used.DiskMiB, &used.GPU, &fresh)
	if err != nil {
		return false, err
	}
	if host.SharedStoragePool != "" {
		// Disk quota is charged against the shared pool as a whole; the host reports the actual free space on that mount.
		used.DiskMiB = 0
		fresh = fresh && host.Capacity.DiskMiB > 0
		var migrating Capacity
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(sum(p.vcpu),0),COALESCE(sum(p.memory_mib),0)
			FROM cmp_kvm_live_migrations AS m JOIN cmp_kvm_placements AS p USING (placement_id)
			WHERE (m.tenant_id,m.project_id,m.site_id,m.target_host)=($1,$2,$3,$4)
			  AND m.status IN ('approved','dispatched','source_departed')`,
			actor.Tenant, actor.Project, host.Site, host.ID).Scan(&migrating.VCPU, &migrating.MemoryMiB)
		if err != nil {
			return false, err
		}
		used.VCPU += migrating.VCPU
		used.MemoryMiB += migrating.MemoryMiB
	}
	return fresh && requested.fits(host.Capacity, used), nil
}
