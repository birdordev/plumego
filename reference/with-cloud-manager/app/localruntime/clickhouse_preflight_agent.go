package localruntime

import (
	"context"
	"errors"
)

func (a agent) pollClickHousePreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeClickHouseProfiles(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, clickHouseSegment, targets, catalogErr,
		func(ctx context.Context, work clickHousePreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareClickHousePreflight(ctx, work, targets[work.Profile].Mode, paths[work.Profile])
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, clickHouseSegment, work, lease, describeClickHouseProfiles)
				},
			)
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}
