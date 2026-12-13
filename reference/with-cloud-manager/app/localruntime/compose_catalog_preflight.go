package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"with-cloud-manager/internal/identity"
)

const ComposeCatalogMigration = "0416_local_compose_catalog"

type composeCatalogTargets map[string]composeCatalogTarget

type composeCatalogInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
}

func composeCatalogPreflights() connectorPreflights[composeCatalogTargets, composeCatalogInput] {
	return connectorPreflights[composeCatalogTargets, composeCatalogInput]{
		table: "cmp_local_compose_preflights", catalog: "compose_targets", events: "local_compose_preflight_",
	}
}

func (t composeCatalogTargets) empty() bool { return len(t) == 0 }

func (t composeCatalogTargets) valid() bool {
	if t == nil || len(t) > maxComposeCatalogBundles*5 {
		return false
	}
	for key, item := range t {
		if key != item.key() || !item.valid() {
			return false
		}
	}
	return true
}

func (i composeCatalogInput) preflightID() string { return i.ID }

func (i composeCatalogInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation)
}

func (i composeCatalogInput) matches(t composeCatalogTargets) bool {
	found, ok := t[i.Profile]
	return ok && found.Generation == i.Generation
}

func (i composeCatalogInput) matchesPlan(p OperationPlan) bool {
	m, ok := p.composeCatalogManifest()
	return p.valid() && ok && m.Target.key() == i.Profile && m.Target.Generation == i.Generation
}

func (i composeCatalogInput) matchesCatalogPlan(t composeCatalogTargets, p OperationPlan) bool {
	m, ok := p.composeCatalogManifest()
	return ok && m.Target.key() == i.Profile && m.Target.Generation == i.Generation && t[i.Profile] == m.Target
}

func checkComposeCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	m, ok := plan.composeCatalogManifest()
	if !ok {
		return ErrConflict
	}
	t, err := composeCatalogPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if t[m.Target.key()] != m.Target {
		return ErrConflict
	}
	return nil
}

func PruneComposeCatalogPreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return composeCatalogPreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollComposeCatalog(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := composeCatalogEntries(ctx, a.config)
	return pollConnectorPreflight(a, ctx, token, "compose", targets, catalogErr,
		func(ctx context.Context, work composeCatalogInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			return prepareComposeCatalog(ctx, a.config, work, targets[work.Profile], paths[work.Profile])
		})
}

func prepareComposeCatalog(ctx context.Context, cfg collectorConfig, work composeCatalogInput, target composeCatalogTarget, path string) (*OperationPlan, error) {
	if path == "" || work.Profile != target.key() || work.Generation != target.Generation {
		return nil, ErrConflict
	}
	bundle, profile, err := describeComposeCatalogBundle(cfg, path)
	if err != nil || bundle.SHA256 != target.BundleSHA {
		return nil, errors.Join(ErrConflict, err)
	}
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	resolved, err := planCompose(ctx, profile, target.Action, func(ctx context.Context) error {
		return profile.verifyEngine(ctx, client)
	}, profile.run)
	if err != nil {
		return nil, err
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil || digest(raw) != resolved.ConfigSHA256 {
		return nil, errors.Join(ErrConflict, err)
	}
	state, err := readComposeCatalogState(ctx, client, resolved, target.LoopbackPort)
	if err != nil || !validComposeCatalogState(target.Action, resolved.ConfigSHA256, state.configuration) {
		return nil, errors.Join(ErrConflict, err)
	}
	images, volumes, err := composeCatalogResources(raw, resolved)
	if err != nil {
		return nil, err
	}
	dependencies, external, err := observeComposeCatalogDependencies(ctx, client, target.Action, target.Project, images, volumes)
	if err != nil {
		return nil, err
	}
	m := composeCatalogManifest{Target: target, Resolved: resolved, CurrentConfigSHA: state.configuration,
		InstancesSHA: state.instances, DependenciesSHA: dependencies, Images: images, ExternalVolumes: external}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	plan := OperationPlan{Kind: "compose", Target: target.Project, Version: target.Version, Action: target.Action,
		ArtifactSHA256: resolved.ArtifactDigest(), BaselineSHA256: state.baseline, Manifest: string(body)}
	plan.SHA256 = plan.composeCatalogFingerprint()
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}
