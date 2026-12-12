package localruntime

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

func (a agent) pollNativeLNMPPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := nativeLNMPTargets(ctx, a.config.NativeLNMPReleases)
	return pollConnectorPreflight(a, ctx, token, "native-lnmp", targets, catalogErr,
		func(ctx context.Context, work NativeLNMPPreflightInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			return prepareNativeLNMPPreflight(ctx, work, paths[work.Profile])
		})
}

func nativeLNMPTargets(ctx context.Context, profiles []string) (NativeLNMPTargets, map[string]string, error) {
	targets := make(NativeLNMPTargets)
	paths := make(map[string]string)
	var catalogErr error
	for _, path := range profiles {
		if err := ctx.Err(); err != nil {
			return NativeLNMPTargets{}, nil, errors.Join(catalogErr, err)
		}
		target, err := delivery.DescribeNativeLNMPConsoleTarget(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		if target == nil {
			continue
		}
		key := target.Plan.ConsoleKey()
		if _, duplicate := paths[key]; duplicate {
			return NativeLNMPTargets{}, nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = *target, path
	}
	if !targets.valid() {
		return NativeLNMPTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, paths, catalogErr
}

func prepareNativeLNMPPreflight(ctx context.Context, work NativeLNMPPreflightInput, path string) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrMissing
	}
	target, err := delivery.DescribeNativeLNMPConsoleTarget(path)
	if err != nil {
		return nil, err
	}
	if target == nil || target.Plan.ConsoleKey() != work.Profile || !work.matches(NativeLNMPTargets{work.Profile: *target}) {
		return nil, ErrConflict
	}
	intent, err := delivery.PlanNativeLNMPConsoleApproval(ctx, path, work.Action, work.Generation)
	if err != nil {
		return nil, err
	}
	plan, err := nativeLNMPPlan(intent)
	if err != nil {
		return nil, err
	}
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
