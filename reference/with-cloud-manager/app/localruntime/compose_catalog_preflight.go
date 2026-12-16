package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const ComposeCatalogMigration = "0416_local_compose_catalog"

type composeCatalogTargets map[string]composeCatalogTarget

type composeCatalogInput struct {
	ID           string                 `json:"id"`
	Profile      string                 `json:"profile"`
	Generation   string                 `json:"generation"`
	Draft        *delivery.ComposeDraft `json:"draft,omitempty"`
	ProjectScope *composeProjectScope   `json:"project_scope,omitempty"`
}

type composeProjectScope struct {
	Project      string `json:"project"`
	Runtime      string `json:"runtime"`
	EngineSHA256 string `json:"engine_sha256"`
}

func (s *composeProjectScope) valid() bool {
	return s == nil || validLabel.MatchString(s.Project) && (s.Runtime == "docker" || s.Runtime == "podman") && validSHA(s.EngineSHA256)
}

func (s *composeProjectScope) matches(target composeCatalogTarget, engine string) bool {
	return s == nil || s.Project == target.Project && s.Runtime == target.Runtime && s.EngineSHA256 == engine && s.EngineSHA256 == target.EngineSHA256
}

func composeCatalogPreflights() connectorPreflights[composeCatalogTargets, composeCatalogInput] {
	return connectorPreflights[composeCatalogTargets, composeCatalogInput]{
		table: "cmp_local_compose_preflights", catalog: "compose_targets", events: "local_compose_preflight_",
		claimAliases: composeCatalogTargets.legacyClaimKeys,
	}
}

func (t composeCatalogTargets) legacyClaimKeys() map[string][]string {
	aliases := make(map[string][]string, len(t))
	for _, target := range t {
		if target.KeyVersion == 2 {
			key := target.legacyKey()
			aliases[key] = append(aliases[key], target.Generation)
		}
	}
	return aliases
}

func (t composeCatalogTargets) empty() bool { return len(t) == 0 }

func (t composeCatalogTargets) valid() bool {
	if t == nil || len(t) > maxComposeCatalogBundles*(6+maxComposeVolumeCleanup)+maxComposeRevisionRoots*delivery.MaxComposeRevisions*4 {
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
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation) && (i.Draft == nil || i.Draft.Valid("")) && i.ProjectScope.valid()
}

func (i composeCatalogInput) matches(t composeCatalogTargets) bool {
	_, found := t.matchInput(i)
	return found
}

func (i composeCatalogInput) matchesTarget(t composeCatalogTarget) bool {
	return t.Generation == i.Generation && (i.Profile == t.key() || i.Profile == t.legacyKey()) &&
		(i.Draft == nil || t.Editable && i.Draft.Valid(t.Template)) && i.ProjectScope.matches(t, t.EngineSHA256)
}

func (t composeCatalogTargets) matchInput(i composeCatalogInput) (composeCatalogTarget, bool) {
	if target, found := t[i.Profile]; found && i.matchesTarget(target) {
		return target, true
	}
	var match composeCatalogTarget
	for _, target := range t {
		if i.matchesTarget(target) {
			if match.Project != "" {
				return composeCatalogTarget{}, false
			}
			match = target
		}
	}
	return match, match.Project != ""
}

func (t composeCatalogTargets) matchApproval(approved composeCatalogTarget, engine string) (composeCatalogTarget, bool) {
	scoped := approved
	scoped.KeyVersion, scoped.EngineSHA256 = 2, engine
	for _, key := range []string{scoped.key(), approved.legacyKey()} {
		if current, found := t[key]; found && current.matchesApproval(approved, engine) {
			return current, true
		}
	}
	return composeCatalogTarget{}, false
}

func (i composeCatalogInput) matchesPlan(p OperationPlan) bool {
	if p.Kind == composeVolumeKind {
		m, ok := p.composeVolumeCatalogManifest()
		return ok && p.valid() && i.Draft == nil && i.matchesTarget(m.Target) &&
			i.ProjectScope.matches(m.Target, m.EngineSHA)
	}
	m, ok := p.composeCatalogManifest()
	target := m.authorizationTarget()
	return ok && p.valid() && i.matchesTarget(target) &&
		i.ProjectScope.matches(target, m.Resolved.EngineSHA256) &&
		(i.Draft == nil && m.Edit == nil || i.Draft != nil && m.Edit != nil && *i.Draft == m.Edit.Draft)
}

func (i composeCatalogInput) matchesCatalogPlan(t composeCatalogTargets, p OperationPlan) bool {
	current, found := t.matchInput(i)
	if !found || !i.matchesPlan(p) {
		return false
	}
	if p.Kind == composeVolumeKind {
		m, ok := p.composeVolumeCatalogManifest()
		return ok && current.matchesApproval(m.Target, m.EngineSHA)
	}
	m, ok := p.composeCatalogManifest()
	return ok && current.matchesApproval(m.authorizationTarget(), m.Resolved.EngineSHA256)
}

func checkComposeCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	var target composeCatalogTarget
	var engine string
	var ok bool
	if plan.Kind == composeVolumeKind {
		var m composeVolumeCatalogManifest
		m, ok = plan.composeVolumeCatalogManifest()
		target = m.Target
		engine = m.EngineSHA
	} else {
		var m composeCatalogManifest
		m, ok = plan.composeCatalogManifest()
		target = m.authorizationTarget()
		engine = m.Resolved.EngineSHA256
	}
	if !ok {
		return ErrConflict
	}
	t, err := composeCatalogPreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if _, found := t.matchApproval(target, engine); !found {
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
	targets, entries, catalogErr := composeCatalogEntries(ctx, a.config)
	return pollConnectorPreflight(a, ctx, token, "compose", targets, catalogErr,
		func(ctx context.Context, work composeCatalogInput) (*OperationPlan, error) {
			ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
			defer cancel()
			target, found := targets.matchInput(work)
			if !found {
				return nil, ErrConflict
			}
			return prepareComposeCatalog(ctx, a.config, work, target, entries[target.key()])
		})
}

func prepareComposeCatalog(ctx context.Context, cfg collectorConfig, work composeCatalogInput, target composeCatalogTarget, entry composeCatalogEntry) (*OperationPlan, error) {
	if entry.Bundle == "" || !work.matchesTarget(target) {
		return nil, ErrConflict
	}
	bundle, profile, err := describeComposeCatalogBundle(cfg, entry.Bundle)
	if err != nil || bundle.SHA256 != target.BundleSHA {
		return nil, errors.Join(ErrConflict, err)
	}
	bound, err := entry.bindTarget(target, profile)
	if err != nil || bound != target || !entry.bindsComposeImages(bundle.Application) {
		return nil, errors.Join(ErrConflict, err)
	}
	if target.Action == composeVolumeRemove {
		if !slices.Contains(entry.VolumeCleanup, target.Volume) {
			return nil, ErrConflict
		}
		return prepareComposeCatalogVolume(ctx, target, profile)
	}
	if target.Action == composeUninstallAction {
		return prepareComposeUninstall(ctx, work, target, profile, entry)
	}
	if work.Draft != nil {
		return prepareComposeEdit(ctx, cfg, work, target, entry, bundle)
	}
	return prepareComposeCandidate(ctx, cfg, work, target, entry, profile, nil)
}

func prepareComposeCandidate(ctx context.Context, cfg collectorConfig, work composeCatalogInput, target composeCatalogTarget,
	entry composeCatalogEntry, profile ComposeProfile, edit *composeEdit,
) (*OperationPlan, error) {
	client, closeClient, err := localDockerClient(profile.Socket)
	if err != nil {
		return nil, err
	}
	defer closeClient()
	if err := profile.verifyEngine(ctx, client); err != nil {
		return nil, err
	}
	raw, err := profile.run(ctx, "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	resolved, probe, err := resolveComposePlan(profile, target.Action, raw)
	if err != nil {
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
	dependencies, err := readComposeCatalogDependencies(ctx, client, profile.Runtime, target.Action, target.Project, images, volumes)
	if err != nil {
		return nil, err
	}
	pending := dependencies.pending(images)
	if len(pending) != 0 {
		if _, err := entry.prepareImagePulls(images, pending); err != nil {
			return nil, err
		}
	} else if err := dryRunCompose(ctx, profile.run, target.Action); err != nil {
		return nil, err
	}
	if err := profile.verifyEngine(ctx, client); err != nil {
		return nil, err
	}
	current, err := profile.run(ctx, "config", "--format", "json")
	if err != nil || digest(current) != resolved.ConfigSHA256 {
		return nil, errors.Join(ErrConflict, err)
	}
	diff, err := previewComposeDiff(ctx, cfg, resolved, profile, state, raw)
	if err != nil {
		return nil, err
	}
	if edit != nil {
		if err := verifyComposeEditBaseline(cfg, entry, edit.Anchor, state, diff); err != nil {
			return nil, err
		}
	}
	m := composeCatalogManifest{Target: target, Resolved: resolved, CurrentConfigSHA: state.configuration,
		InstancesSHA: state.instances, DependenciesSHA: dependencies.fingerprint(images),
		Images: images, ExternalVolumes: dependencies.external, PullImages: pending, Diff: &diff, Edit: edit}
	if probe != nil {
		if probe.service != "web" || probe.port != target.LoopbackPort {
			return nil, ErrConflict
		}
		m.ReadinessVersion = probe.version
	}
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
