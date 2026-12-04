package controller

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func isClusterObservationSchedule(kind provider.Kind) bool {
	switch kind {
	case NodeScheduleKind, ClaimScheduleKind, ServiceScheduleKind, IngressScheduleKind, NodePoolScheduleKind, WorkloadScheduleKind, WorkloadWatchScheduleKind:
		return true
	default:
		return false
	}
}

func checkScheduleTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region, target string, kind provider.Kind) error {
	if kind == IdleScheduleKind {
		_, err := inventory.ResolveOwnedInstanceObservation(ctx, tx, actor, account, region, target)
		return err
	}
	if isClusterObservationSchedule(kind) {
		return inventory.CheckClusterObservationTarget(ctx, tx, actor, account, region, target)
	}
	if kind == CacheBackupScheduleKind {
		return inventory.CheckCacheBackupTarget(ctx, tx, actor, account, region, target)
	}
	return checkDatabaseScheduleTarget(ctx, tx, actor, account, region, target, kind)
}
