package localruntime

import (
	"context"
	"errors"
)

func (a agent) pollSiteRecoveryPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeSiteRecoveryProfiles(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, siteRecoverySegment, targets, catalogErr,
		func(ctx context.Context, work siteRecoveryPreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareSiteRecoveryPreflight(ctx, work, paths[work.Profile])
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, siteRecoverySegment, work, lease, describeSiteRecoveryProfiles)
				},
			)
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}
