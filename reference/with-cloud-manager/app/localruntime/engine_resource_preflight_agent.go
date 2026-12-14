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
	targets, profiles, configErr := a.config.loadResourceTargets(a.config.PodmanResources, "podman")
	if targets == nil {
		return configErr
	}
	return pollConnectorPreflight(a, ctx, token, "podman", targets, configErr, func(ctx context.Context, work PodmanPreflightInput) (*OperationPlan, error) {
		return prepareResourcePreflight(ctx, work, profiles[work.Profile], "podman")
	})
}

func (a agent) pollDockerResourcePreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, profiles, configErr := a.config.loadResourceTargets(a.config.DockerResources, "docker")
	if targets == nil {
		targets = make(PodmanTargets)
	}
	return pollConnectorPreflight(a, ctx, token, dockerResourceSegment, targets, configErr, func(ctx context.Context, work dockerResourcePreflightInput) (*OperationPlan, error) {
		return prepareResourcePreflight(ctx, PodmanPreflightInput(work), profiles[work.Profile], "docker")
	})
}

func (cfg collectorConfig) loadResourceTargets(files []string, runtime string) (PodmanTargets, map[string]PodmanResourceProfile, error) {
	targets := make(PodmanTargets, len(files))
	profiles := make(map[string]PodmanResourceProfile, len(files))
	engines := make(map[string]bool, len(files))
	var configErr error
	for _, path := range files {
		profile, err := cfg.readResourceProfile(path, runtime)
		if err != nil {
			configErr = errors.Join(configErr, err)
			continue
		}
		if _, duplicate := profiles[profile.Name]; duplicate || runtime == "docker" && engines[profile.EngineID] {
			return nil, nil, errors.Join(configErr, ErrConflict)
		}
		options, err := profile.preflightTargets()
		if err != nil {
			return nil, nil, errors.Join(configErr, err)
		}
		profiles[profile.Name], targets[profile.Name] = profile, options
		engines[profile.EngineID] = true
	}
	return targets, profiles, configErr
}

func prepareResourcePreflight(ctx context.Context, work PodmanPreflightInput, profile PodmanResourceProfile, runtime string) (*OperationPlan, error) {
	options, err := profile.preflightTargets()
	if err != nil {
		return nil, err
	}
	if profile.Name != work.Profile || !work.matches(PodmanTargets{profile.Name: options}) {
		return nil, ErrConflict
	}
	engine, err := profile.connect(runtime)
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
