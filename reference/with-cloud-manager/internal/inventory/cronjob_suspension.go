package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

func ReadCronJobSuspensionTarget(ctx context.Context, tx *sql.Tx, scope MutationTarget, id, snapshot string,
	change provider.CronJobSuspensionChange,
) (int64, error) {
	target := provider.WorkloadScaleTarget{UID: change.UID, Namespace: change.Namespace, Kind: "CronJob", Name: change.Name}
	item, err := readWorkloadScaleTarget(ctx, tx, scope, id, snapshot, target, true)
	if err != nil {
		return 0, err
	}
	current := item.Suspended != nil && *item.Suspended
	if item.Generation <= 0 || current == change.Suspended {
		return 0, identity.ErrAccountStale
	}
	return item.Generation, nil
}
