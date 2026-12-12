package localruntime

import (
	"context"
	"errors"
)

func (a agent) pollPodmanPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets := make(PodmanTargets, len(a.config.PodmanResources))
	profiles := make(map[string]PodmanResourceProfile, len(a.config.PodmanResources))
	var configErr error
	for _, path := range a.config.PodmanResources {
		profile, err := readPodmanProfile(path)
		if err != nil {
			configErr = errors.Join(configErr, err)
			continue
		}
		if _, duplicate := profiles[profile.Name]; duplicate {
			return errors.Join(configErr, ErrConflict)
		}
		options, err := profile.preflightTargets()
		if err != nil {
			return errors.Join(configErr, err)
		}
		profiles[profile.Name], targets[profile.Name] = profile, options
	}
	return pollConnectorPreflight(a, ctx, token, "podman", targets, configErr, func(ctx context.Context, work PodmanPreflightInput) (*OperationPlan, error) {
		return preparePodmanPreflight(ctx, work, profiles[work.Profile])
	})
}

func preparePodmanPreflight(ctx context.Context, work PodmanPreflightInput, profile PodmanResourceProfile) (*OperationPlan, error) {
	options, err := profile.preflightTargets()
	if err != nil {
		return nil, err
	}
	if profile.Name != work.Profile || !work.matches(PodmanTargets{profile.Name: options}) {
		return nil, ErrConflict
	}
	engine, err := profile.connect()
	if err != nil {
		return nil, err
	}
	defer engine.close()
	plan, err := engine.preflight(ctx, work.Action, work.Resource)
	if err != nil {
		return nil, err
	}
	return &plan, nil
}
