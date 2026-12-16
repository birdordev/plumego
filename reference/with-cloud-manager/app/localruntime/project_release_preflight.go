package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const ProjectReleasePreflightMigration = "0418_local_project_release_preflight"

const projectReleaseSegment = "project-release"

type projectReleaseTarget struct {
	delivery.ProjectReleaseDescriptor
	Action       string                             `json:"action"`
	Registration delivery.ProjectRegistrationPolicy `json:"registration,omitzero"`
	DataBackup   delivery.ProjectDataBackupPolicy   `json:"data_backup,omitzero"`
	SeedSHA      string                             `json:"seed_sha256,omitempty"`
	SeedPrefix   string                             `json:"seed_prefix,omitempty"`
	RestoreSHA   string                             `json:"restore_sha256,omitempty"`
	Reclaim      delivery.ProjectReclaimPolicy      `json:"reclaim,omitzero"`
}

func (t projectReleaseTarget) key() string {
	key := "native-project\x00" + t.Name + "\x00" + t.Version + "\x00" + t.Action
	if t.Action == projectRegistrationAction {
		key += "\x00" + t.Registration.NamePrefix
	}
	return digest([]byte(key))
}

func (t projectReleaseTarget) valid() bool {
	if t.Action == delivery.ProjectDataSeed {
		prefix, ok := strings.CutSuffix(t.SeedPrefix, "-")
		return ok && len(t.SeedPrefix) <= 40 && delivery.ValidNativeProjectName(prefix) && t.Valid() && validSHA(t.SeedSHA) &&
			t.RestoreSHA == "" && t.DataBackup == (delivery.ProjectDataBackupPolicy{}) &&
			t.Registration == (delivery.ProjectRegistrationPolicy{}) && t.Reclaim == (delivery.ProjectReclaimPolicy{})
	}
	if t.SeedSHA != "" || t.SeedPrefix != "" {
		return false
	}
	if t.Action == delivery.ProjectDataRestore {
		return t.Valid() && t.DataBackup.Valid() && validSHA(t.RestoreSHA) &&
			t.Registration == (delivery.ProjectRegistrationPolicy{}) && t.Reclaim == (delivery.ProjectReclaimPolicy{})
	}
	if t.RestoreSHA != "" {
		return false
	}
	if t.Action == delivery.ProjectDataBackup || t.Action == delivery.ProjectDataReclaim {
		return t.Valid() && t.DataBackup.Valid() && t.Registration == (delivery.ProjectRegistrationPolicy{}) &&
			t.Reclaim == (delivery.ProjectReclaimPolicy{})
	}
	if t.DataBackup != (delivery.ProjectDataBackupPolicy{}) {
		return false
	}
	if t.Action == projectRegistrationAction {
		ceiling := t.Registration.MaxStopTimeoutSeconds
		return t.Valid() && t.Registration.Valid() && (ceiling == 0 || t.StopTimeoutSeconds <= ceiling) &&
			t.Reclaim == (delivery.ProjectReclaimPolicy{})
	}
	if t.Action == delivery.ProjectReclaim {
		return t.Valid() && t.Reclaim.Valid() && t.Registration == (delivery.ProjectRegistrationPolicy{})
	}
	return t.Reclaim == (delivery.ProjectReclaimPolicy{}) && t.Registration == (delivery.ProjectRegistrationPolicy{}) && t.Valid() && (t.Action == "deploy" || t.Action == "rollback" || t.Action == delivery.ProjectRetire || delivery.ProjectServiceAction(t.Action))
}

func projectReleaseActions() []string {
	return []string{"deploy", "rollback", "start", "stop", "restart", delivery.ServiceEnableAtBoot, delivery.ServiceDisableAtBoot}
}

type projectReleaseTargets map[string]projectReleaseTarget

func (t projectReleaseTargets) empty() bool { return len(t) == 0 }

func (t projectReleaseTargets) valid() bool {
	actions := projectReleaseActions()
	if t == nil || len(t) > delivery.MaxProjectReleaseProfiles*(len(actions)+1)+maxProjectRegistrations+4*maxProjectDataBackups {
		return false
	}
	for key, item := range t {
		if !item.valid() || item.key() != key {
			return false
		}
	}
	return true
}

type projectReleasePreflightInput struct {
	ID          string                             `json:"id"`
	Profile     string                             `json:"profile"`
	Generation  string                             `json:"generation"`
	Limits      *delivery.ProjectResourceLimits    `json:"limits,omitempty"`
	Draft       *delivery.ProjectRegistrationDraft `json:"registration,omitempty"`
	DataSeed    *projectDataSeedInput              `json:"data_seed,omitempty"`
	DataRestore *projectDataRestoreInput           `json:"data_restore,omitempty"`
	DataReclaim *projectDataReclaimSource          `json:"data_reclaim,omitempty"`
}

func (i projectReleasePreflightInput) preflightID() string { return i.ID }

func (i projectReleasePreflightInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation) &&
		(i.Limits == nil || i.Limits.Valid()) && (i.Draft == nil || i.Limits == nil && i.Draft.Valid()) &&
		(i.DataReclaim == nil || i.Draft == nil && i.Limits == nil && i.DataReclaim.valid()) &&
		(i.DataRestore == nil || i.Draft == nil && i.Limits == nil && i.DataReclaim == nil && i.DataRestore.valid()) &&
		(i.DataSeed == nil || i.Draft == nil && i.Limits == nil && i.DataReclaim == nil && i.DataRestore == nil && i.DataSeed.valid())
}

func (i projectReleasePreflightInput) matches(targets projectReleaseTargets) bool {
	target, ok := targets[i.Profile]
	if !ok || target.Generation != i.Generation || (target.Action == delivery.ProjectDataReclaim) != (i.DataReclaim != nil) ||
		(target.Action == delivery.ProjectDataRestore) != (i.DataRestore != nil) || (target.Action == delivery.ProjectDataSeed) != (i.DataSeed != nil) {
		return false
	}
	if i.DataSeed != nil {
		return i.DataSeed.matches(target)
	}
	if target.Action == projectRegistrationAction {
		return i.Draft != nil && i.Limits == nil && target.Registration.Allows(*i.Draft)
	}
	return i.Draft == nil && (i.Limits == nil ||
		target.Action == "deploy" && target.EditableLimits.Allows(*i.Limits))
}

func (i projectReleasePreflightInput) matchesPlan(plan OperationPlan) bool {
	m, ok := plan.projectReleaseManifest()
	if !ok || !plan.valid() || m.Target.key() != i.Profile || m.Target.Generation != i.Generation {
		return false
	}
	if (m.DataReclaim != nil) != (i.DataReclaim != nil) ||
		m.DataReclaim != nil && m.DataReclaim.Source != *i.DataReclaim {
		return false
	}
	if (m.DataSeed != nil) != (i.DataSeed != nil) ||
		m.DataSeed != nil && (m.DataSeed.Project != i.DataSeed.Project || m.DataSeed.Source != i.DataSeed.Source) {
		return false
	}
	if (m.DataRestore != nil) != (i.DataRestore != nil) ||
		m.DataRestore != nil && (m.DataRestore.Source != i.DataRestore.Source ||
			!m.DataRestore.Plan.ReferenceAt.Equal(i.DataRestore.ReferenceAt) ||
			!m.DataRestore.Objectives.equal(i.DataRestore.Objectives) ||
			m.DataRestore.Plan.Bundle != delivery.ProjectDataRestoreBundle(i.ID)) {
		return false
	}
	if m.DataBackup != nil && m.DataBackup.Snapshot != delivery.ProjectDataSnapshotID(i.ID) {
		return false
	}
	if m.Registration != nil {
		return i.Draft != nil && i.Limits == nil && *i.Draft == m.Registration.Draft
	}
	if i.Draft != nil {
		return false
	}
	if m.Edit == nil {
		return i.Limits == nil
	}
	return i.Limits != nil && m.Edit.Limits == *i.Limits
}

func (i projectReleasePreflightInput) matchesCatalogPlan(targets projectReleaseTargets, plan OperationPlan) bool {
	m, ok := plan.projectReleaseManifest()
	return ok && i.matchesPlan(plan) && targets[i.Profile] == m.Target
}

func projectReleasePreflights() connectorPreflights[projectReleaseTargets, projectReleasePreflightInput] {
	return connectorPreflights[projectReleaseTargets, projectReleasePreflightInput]{
		table: "cmp_local_project_release_preflights", catalog: "project_release_targets", events: "local_project_release_preflight_", renewable: true, checkInput: checkProjectReleaseInput,
	}
}

func checkProjectReleaseCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	m, ok := plan.projectReleaseManifest()
	if !ok {
		return ErrConflict
	}
	targets, err := projectReleasePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[m.Target.key()] != m.Target || plan.Action == delivery.ProjectReclaim && time.Now().Before(m.Target.Reclaim.ProtectUntil) {
		return ErrConflict
	}
	return checkProjectReleaseReferences(ctx, tx, scope, connector, m)
}

func PruneProjectReleasePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return projectReleasePreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollProjectReleasePreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeProjectReleaseCatalog(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, projectReleaseSegment, targets, catalogErr,
		func(ctx context.Context, work projectReleasePreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					if work.Draft != nil {
						return prepareProjectRegistration(ctx, a.config, paths[work.Profile], targets[work.Profile], *work.Draft)
					}
					var limits delivery.ProjectResourceLimits
					if work.Limits != nil {
						limits = *work.Limits
					}
					target := targets[work.Profile]
					switch target.Action {
					case delivery.ProjectReclaim:
						return prepareProjectReclaim(ctx, a.config, paths[work.Profile], target)
					case delivery.ProjectDataSeed:
						if work.DataSeed != nil {
							for _, profile := range a.config.ProjectDataBackups {
								if profile.Project == target.Name {
									return prepareProjectDataSeed(ctx, a.config, profile, target, *work.DataSeed)
								}
							}
						}
						return nil, ErrConflict
					case delivery.ProjectDataRestore:
						if work.DataRestore != nil {
							for _, profile := range a.config.ProjectDataBackups {
								if profile.Project == target.Name {
									return prepareProjectDataRestore(ctx, a.config, profile, target, work.ID, *work.DataRestore)
								}
							}
						}
						return nil, ErrConflict
					case delivery.ProjectDataReclaim:
						if work.DataReclaim == nil {
							return nil, ErrConflict
						}
						return prepareProjectDataReclaim(ctx, a.config, paths[work.Profile], target, *work.DataReclaim)
					case delivery.ProjectDataBackup:
						return prepareProjectDataBackup(ctx, a.config, paths[work.Profile], target, work.ID)
					}
					return prepareProjectReleasePreflight(ctx, paths[work.Profile], targets[work.Profile], limits)
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, projectReleaseSegment, work, lease, describeProjectReleaseCatalog)
				},
			)
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func describeProjectReleaseCatalog(ctx context.Context, cfg collectorConfig) (projectReleaseTargets, map[string]string, error) {
	actions := projectReleaseActions()
	targets := make(projectReleaseTargets, len(cfg.ProjectReleases)*len(actions))
	paths := make(map[string]string, len(cfg.ProjectReleases)*len(actions))
	if !cfg.ProjectReleaseConsole {
		return targets, paths, nil
	}
	releasePaths, err := cfg.projectReleasePaths()
	if err != nil {
		return targets, paths, err
	}
	var catalogErr error
	reclaimProjects := make(map[string]struct{})
	slices.Sort(releasePaths)
	for _, path := range releasePaths {
		if err := ctx.Err(); err != nil {
			return make(projectReleaseTargets), nil, errors.Join(catalogErr, err)
		}
		descriptor, err := delivery.DescribeProjectRelease(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		retired, err := delivery.ProjectRetired(descriptor.Name)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		if retired {
			if cfg.ProjectRetentionSeconds > 0 && filepath.Dir(path) == cfg.ProjectRegistry {
				if _, advertised := reclaimProjects[descriptor.Name]; !advertised {
					reclaimProjects[descriptor.Name] = struct{}{}
					_, policy, err := delivery.DescribeProjectReclaim(ctx, path, cfg.projectRetention())
					if err != nil {
						catalogErr = errors.Join(catalogErr, err)
						continue
					}
					target := projectReleaseTarget{ProjectReleaseDescriptor: descriptor, Action: delivery.ProjectReclaim, Reclaim: policy}
					targets[target.key()], paths[target.key()] = target, path
				}
			}
			continue
		}
		profileActions := actions
		if cfg.ProjectRegistry != "" && filepath.Dir(path) == cfg.ProjectRegistry {
			profileActions = slices.Concat(actions, []string{delivery.ProjectRetire})
		}
		for _, action := range profileActions {
			target := projectReleaseTarget{ProjectReleaseDescriptor: descriptor, Action: action}
			key := target.key()
			if _, duplicate := targets[key]; duplicate || !target.valid() {
				return make(projectReleaseTargets), nil, errors.Join(catalogErr, ErrConflict)
			}
			targets[key], paths[key] = target, path
		}
	}
	for _, backup := range cfg.ProjectDataBackups {
		if backup.SeedTemplate != "" {
			target, err := describeProjectDataSeedTarget(ctx, cfg, backup)
			if err == nil {
				targets[target.key()], paths[target.key()] = target, backup.Repository
			} else if !errors.Is(err, os.ErrNotExist) {
				catalogErr = errors.Join(catalogErr, err)
			}
		}
		if backup.RestoreDirectory != "" {
			target, err := describeProjectDataRestoreTarget(ctx, cfg, backup)
			if err == nil {
				targets[target.key()], paths[target.key()] = target, backup.Repository
			} else if !errors.Is(err, os.ErrNotExist) {
				catalogErr = errors.Join(catalogErr, err)
			}
		}
		descriptor, policy, _, err := delivery.DescribeProjectDataBackup(ctx, cfg.ProjectRegistry, backup.Project, backup.Repository, false)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		target := projectReleaseTarget{ProjectReleaseDescriptor: descriptor, Action: delivery.ProjectDataBackup, DataBackup: policy}
		targets[target.key()], paths[target.key()] = target, backup.Repository
		if backup.AllowReclaim {
			target.Action = delivery.ProjectDataReclaim
			targets[target.key()], paths[target.key()] = target, backup.Repository
		}
	}
	for _, path := range cfg.ProjectRegistrations {
		target, err := describeProjectRegistration(path, cfg.ProjectRegistry)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		key := target.key()
		if _, duplicate := targets[key]; duplicate {
			return make(projectReleaseTargets), nil, errors.Join(catalogErr, ErrConflict)
		}
		targets[key], paths[key] = target, path
	}
	return targets, paths, catalogErr
}

func prepareProjectReleasePreflight(ctx context.Context, path string, target projectReleaseTarget, limits delivery.ProjectResourceLimits) (*OperationPlan, error) {
	if path == "" || !target.valid() {
		return nil, ErrConflict
	}
	prepare := delivery.PreviewProjectRelease
	editing := limits != (delivery.ProjectResourceLimits{})
	if editing {
		if target.Action != "deploy" || !target.EditableLimits.Allows(limits) {
			return nil, ErrConflict
		}
		prepare = func(ctx context.Context, path, action string) (delivery.ProjectReleasePreview, error) {
			return delivery.PreviewProjectReleaseWithLimits(ctx, path, action, limits)
		}
	} else if target.Action == delivery.ProjectRetire {
		prepare = func(ctx context.Context, path, _ string) (delivery.ProjectReleasePreview, error) {
			return delivery.PreviewProjectRetirement(ctx, path)
		}
	} else if delivery.ProjectServiceAction(target.Action) {
		prepare = delivery.PreviewProjectControl
	}
	preview, err := prepare(ctx, path, target.Action)
	if err != nil {
		if errors.Is(err, delivery.ErrProjectReleaseIneligible) {
			return nil, errors.Join(ErrConflict, err)
		}
		return nil, err
	}
	manifest := projectReleaseManifest{Target: target, IntentSHA: preview.Intent.SHA256,
		PreviousState: preview.PreviousState, PreviousFragment: preview.PreviousFragment, PreviousStartup: preview.PreviousStartup}
	if editing {
		registered, err := delivery.DescribeProjectRelease(path)
		if err != nil || registered != target.ProjectReleaseDescriptor {
			return nil, errors.Join(ErrConflict, err)
		}
		manifest.Edit = &projectReleaseLimitEdit{Limits: limits, ArtifactSHA256: preview.Candidate.ArtifactSHA256, FragmentSHA256: preview.Candidate.FragmentSHA256}
	} else if preview.Candidate != target.ProjectReleaseDescriptor {
		return nil, ErrConflict
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	plan := projectReleasePlan(preview.Intent)
	plan.Manifest = string(raw)
	plan.SHA256 = plan.projectReleaseFingerprint()
	if !plan.valid() {
		return nil, ErrConflict
	}
	return &plan, nil
}
