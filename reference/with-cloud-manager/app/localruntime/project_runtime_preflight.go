package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const ProjectRuntimePreflightMigration = "0421_local_project_runtime_preflight"

const (
	projectRuntimeSegment     = "project-runtime"
	maxProjectRuntimeProfiles = 32
)

type projectRuntimeTarget struct {
	delivery.ProjectRuntimeInstallPlan
	Generation string `json:"generation"`
}

func (t projectRuntimeTarget) key() string {
	return digest([]byte("native-project-runtime\x00" + t.Kind + "\x00" + t.Version))
}

type projectRuntimeTargets map[string]projectRuntimeTarget

func (t projectRuntimeTargets) empty() bool { return len(t) == 0 }

func (t projectRuntimeTargets) valid() bool {
	if t == nil || len(t) > maxProjectRuntimeProfiles {
		return false
	}
	for key, target := range t {
		if target.key() != key || target.Generation != target.PlanSHA256 || !target.Valid() {
			return false
		}
	}
	return true
}

type projectRuntimePreflightInput struct {
	ID         string `json:"id"`
	Profile    string `json:"profile"`
	Generation string `json:"generation"`
}

func (i projectRuntimePreflightInput) preflightID() string { return i.ID }

func (i projectRuntimePreflightInput) valid() bool {
	return workspaceJobID.MatchString(i.ID) && validSHA(i.Profile) && validSHA(i.Generation)
}

func (i projectRuntimePreflightInput) matches(targets projectRuntimeTargets) bool {
	target, ok := targets[i.Profile]
	return ok && target.Generation == i.Generation
}

func (i projectRuntimePreflightInput) matchesPlan(plan OperationPlan) bool {
	target, ok := plan.runtimeInstallTarget()
	return ok && plan.valid() && target.key() == i.Profile && target.Generation == i.Generation
}

func (i projectRuntimePreflightInput) matchesCatalogPlan(targets projectRuntimeTargets, plan OperationPlan) bool {
	target, ok := plan.runtimeInstallTarget()
	return ok && target.key() == i.Profile && target.Generation == i.Generation && targets[i.Profile] == target
}

func projectRuntimePreflights() connectorPreflights[projectRuntimeTargets, projectRuntimePreflightInput] {
	return connectorPreflights[projectRuntimeTargets, projectRuntimePreflightInput]{
		table: "cmp_local_project_runtime_preflights", catalog: "project_runtime_targets", events: "local_project_runtime_preflight_", renewable: true,
	}
}

func checkProjectRuntimeCatalog(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string, plan OperationPlan) error {
	target, ok := plan.runtimeInstallTarget()
	if !ok {
		return ErrConflict
	}
	targets, err := projectRuntimePreflights().readCatalog(ctx, tx, scope, connector)
	if err != nil {
		return err
	}
	if targets[target.key()] != target {
		return ErrConflict
	}
	return nil
}

func PruneProjectRuntimePreflights(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	return projectRuntimePreflights().prune(ctx, tx, tenant, project)
}

func (a agent) pollProjectRuntimePreflights(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	targets, paths, catalogErr := describeProjectRuntimeCatalog(ctx, a.config)
	var refreshErr error
	err = pollLeasedConnectorPreflight(a, ctx, token, projectRuntimeSegment, targets, catalogErr,
		func(ctx context.Context, work projectRuntimePreflightInput, lease string) (*OperationPlan, error) {
			plan, catalogErr, err := runPreflightWithHeartbeat(ctx,
				func(ctx context.Context) (*OperationPlan, error) {
					return prepareProjectRuntimePreflight(ctx, paths[work.Profile], targets[work.Profile])
				},
				func(ctx context.Context) (error, error) {
					return refreshConnectorPreflight(a, ctx, projectRuntimeSegment, work, lease, describeProjectRuntimeCatalog)
				},
			)
			refreshErr = catalogErr
			return plan, err
		})
	return errors.Join(err, refreshErr)
}

func describeProjectRuntimeCatalog(ctx context.Context, cfg collectorConfig) (projectRuntimeTargets, map[string]string, error) {
	targets := make(projectRuntimeTargets)
	paths := make(map[string]string)
	if !cfg.ProjectRuntimeConsole {
		return targets, paths, nil
	}
	for _, path := range cfg.ProjectRuntimes {
		if err := ctx.Err(); err != nil {
			return make(projectRuntimeTargets), nil, err
		}
		intent, err := delivery.DescribeProjectRuntimeInstall(path)
		if err != nil {
			return make(projectRuntimeTargets), nil, err
		}
		target := projectRuntimeTarget{ProjectRuntimeInstallPlan: intent, Generation: intent.PlanSHA256}
		key := target.key()
		if _, duplicate := targets[key]; duplicate {
			return make(projectRuntimeTargets), nil, ErrConflict
		}
		targets[key], paths[key] = target, path
	}
	return targets, paths, nil
}

func prepareProjectRuntimePreflight(ctx context.Context, path string, target projectRuntimeTarget) (*OperationPlan, error) {
	if path == "" {
		return nil, ErrConflict
	}
	preview, err := delivery.PreviewProjectRuntimeInstall(ctx, path)
	if errors.Is(err, delivery.ErrProjectRuntimeIneligible) {
		return nil, errors.Join(ErrConflict, err)
	}
	if err != nil {
		return nil, err
	}
	if preview.Intent != target.ProjectRuntimeInstallPlan {
		return nil, ErrConflict
	}
	raw, err := json.Marshal(preview)
	if err != nil {
		return nil, err
	}
	return &OperationPlan{Kind: projectRuntimeInstallKind, Target: target.Kind, Version: target.Version, Action: "install",
		SHA256: runtimeInstallPreviewSHA(raw), ArtifactSHA256: target.ArchiveSHA, Manifest: string(raw), Generation: target.Generation}, nil
}
