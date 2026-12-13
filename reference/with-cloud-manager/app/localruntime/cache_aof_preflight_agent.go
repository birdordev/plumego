package localruntime

import (
	"context"
	"errors"
)

func (a agent) pollCacheAOFPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeCacheAOFProfiles(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, cacheAOFSegment, targets, catalogErr,
		func(ctx context.Context, work cacheAOFPreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareCacheAOFPreflight(ctx, work, paths[work.Profile])
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, cacheAOFSegment, work, lease, describeCacheAOFProfiles)
				},
			)
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}
