package localruntime

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/identity"
)

const ContainerLifecyclePreflightMigration = "0424_local_container_lifecycle_preflight"

const containerLifecycleSegment = "container-lifecycle"
const maxContainerLifecycleProfiles = 32

type containerLifecycleTarget struct {
	Observation   *containerLimitObservation `json:"observation,omitempty"`
	Name          string                     `json:"name"`
	Version       string                     `json:"version"`
	Runtime       string                     `json:"runtime"`
	Container     string                     `json:"container"`
	Generation    string                     `json:"generation"`
	RestartPolicy ContainerRestartPolicy     `json:"restart_policy,omitzero"`
	Limits        ContainerResourceLimits    `json:"limits,omitzero"`
}

func (t containerLifecycleTarget) key() string {
	return digest([]byte(t.Name + "\x00" + t.Version))
}

type containerLifecycleTargets map[string]containerLifecycleTarget

func (t containerLifecycleTargets) empty() bool { return len(t) == 0 }

func (t containerLifecycleTargets) valid() bool {
	if t == nil || len(t) > maxContainerLifecycleProfiles {
		return false
	}
	for key, target := range t {
		if target.key() != key || !validLabel.MatchString(target.Name) || !validLabel.MatchString(target.Version) ||
			!validLabel.MatchString(target.Container) || (target.Runtime != "docker" && target.Runtime != "podman") ||
			!validSHA(target.Generation) || !target.RestartPolicy.valid() || !target.Limits.validFor(target.Runtime) || !target.validObservation() {
			return false
		}
	}
	return true
}

type containerLifecyclePreflightInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
	Action     string `json:"action"`
}

func (i containerLifecyclePreflightInput) preflightID() string { return i.ID }

func (i containerLifecyclePreflightInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation) &&
		validContainerLifecycleAction(i.Action)
}

func (i containerLifecyclePreflightInput) matches(catalog containerLifecycleTargets) bool {
	target, ok := catalog[i.Profile]
	return ok && target.Generation == i.Generation
}

func (p OperationPlan) containerLifecycleCatalogBound() bool {
	return p.Kind == containerLifecycleKind && p.Generation != ""
}

func (p OperationPlan) containerLifecycleTarget() (containerLifecycleTarget, bool) {
	if !p.containerLifecycleCatalogBound() {
		return containerLifecycleTarget{}, false
	}
	summary, ok := p.containerLifecycleSummary()
	return containerLifecycleTarget{Name: p.Target, Version: p.Version, Runtime: summary.Runtime, Container: p.Resource,
		Generation: p.Generation, RestartPolicy: summary.RestartPolicy, Limits: summary.Limits}, ok
}

func (i containerLifecyclePreflightInput) matchesPlan(plan OperationPlan) bool {
	target, ok := plan.containerLifecycleTarget()
	return ok && target.key() == i.Profile && target.Generation == i.Generation && plan.Action == i.Action
}

func (i containerLifecyclePreflightInput) matchesCatalogPlan(targets containerLifecycleTargets, plan OperationPlan) bool {
	target, ok := plan.containerLifecycleTarget()
	return ok && i.matchesPlan(plan) && targets[i.Profile].matchesConfig(target)
}

func containerLifecyclePreflights() connectorPreflights[containerLifecycleTargets, containerLifecyclePreflightInput] {
	return connectorPreflights[containerLifecycleTargets, containerLifecyclePreflightInput]{
		table: "cmp_local_container_lifecycle_preflights", catalog: "container_lifecycle_targets", events: "local_container_lifecycle_preflight_",
	}
}

func checkContainerLifecycleCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	target, ok := plan.containerLifecycleTarget()
	if !ok {
		return ErrConflict
	}
	catalog, err := containerLifecyclePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if !catalog[target.key()].matchesConfig(target) {
		return ErrConflict
	}
	return nil
}

func PruneContainerLifecyclePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return containerLifecyclePreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollContainerLifecyclePreflights(ctx context.Context, cache *containerLimitCache) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := containerLifecycleCatalog(a.config)
	cache.attach(targets)
	return pollConnectorPreflight(a, ctx, token, containerLifecycleSegment, targets, catalogErr,
		func(ctx context.Context, input containerLifecyclePreflightInput) (*OperationPlan, error) {
			plan, err := planContainerLifecycle(ctx, paths[input.Profile], input.Action, input.Generation)
			if err != nil {
				return nil, err
			}
			return &plan, nil
		})
}

func containerLifecycleCatalog(cfg collectorConfig) (containerLifecycleTargets, map[string]string, error) {
	targets := make(containerLifecycleTargets)
	paths := make(map[string]string)
	if !cfg.ContainerLifecycleConsole {
		return targets, paths, nil
	}
	for _, path := range cfg.ContainerLifecycles {
		profile, generation, err := readContainerLifecycleProfile(path)
		if err != nil {
			return make(containerLifecycleTargets), nil, err
		}
		target := containerLifecycleTarget{Name: profile.Name, Version: profile.Version, Runtime: profile.Runtime, Container: profile.Container,
			Generation: generation, RestartPolicy: profile.RestartPolicy, Limits: profile.Limits}
		key := target.key()
		if _, duplicate := targets[key]; duplicate {
			return make(containerLifecycleTargets), nil, ErrConflict
		}
		targets[key], paths[key] = target, path
	}
	return targets, paths, nil
}
