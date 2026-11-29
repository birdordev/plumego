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
	case NodePoolScheduleKind, WorkloadScheduleKind, WorkloadWatchScheduleKind:
		return true
	default:
		return false
	}
}

func checkScheduleTarget(ctx context.Context, tx *sql.Tx, actor identity.Scope, account, region, target string, kind provider.Kind) error {
	if isClusterObservationSchedule(kind) {
		return inventory.CheckClusterObservationTarget(ctx, tx, actor, account, region, target)
	}
	return checkDatabaseScheduleTarget(ctx, tx, actor, account, region, target, kind)
}
