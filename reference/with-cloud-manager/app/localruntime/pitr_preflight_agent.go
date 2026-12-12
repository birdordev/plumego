package localruntime

import (
	"context"
	"errors"
)

func (a agent) pollPITRPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describePITRProfiles(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, pitrSegment, targets, catalogErr,
		func(ctx context.Context, work pitrPreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := a.prepareLeasedPITR(ctx, work, lease, targets[work.Profile].Engine, paths[work.Profile])
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func (a agent) prepareLeasedPITR(ctx context.Context, work pitrPreflightInput, lease, engine, path string) (*OperationPlan, error, error) {
	return runPreflightWithHeartbeat(ctx,
		func(ctx context.Context) (*OperationPlan, error) {
			return preparePITRPreflight(ctx, work, engine, path)
		},
		func(ctx context.Context) (error, error) { return a.refreshPITRPreflight(ctx, work, lease) },
	)
}

func (a agent) refreshPITRPreflight(ctx context.Context, work pitrPreflightInput, lease string) (error, error) {
	return refreshConnectorPreflight(a, ctx, pitrSegment, work, lease, describePITRProfiles)
}
