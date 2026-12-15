package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const projectDataSeeded = "data_seeded"
const projectDataSeedNotPublished = "data_seed_not_published"

type projectDataSeedInput struct {
	Project string                         `json:"project"`
	Source  delivery.ProjectDataSeedSource `json:"source"`
}

func (i projectDataSeedInput) valid() bool {
	return delivery.ValidNativeProjectName(i.Project) && workspaceJobID.MatchString(i.Source.Operation) && i.Source.Valid()
}

func (i projectDataSeedInput) matches(target projectReleaseTarget) bool {
	return i.valid() && target.Action == delivery.ProjectDataSeed && i.Project != target.Name && strings.HasPrefix(i.Project, target.SeedPrefix)
}

func projectDataSeedSite(cfg collectorConfig, profile projectDataBackupProfile) delivery.ProjectDataSeedSite {
	return delivery.ProjectDataSeedSite{Registry: cfg.ProjectRegistry, Repository: profile.Repository, RestoreDirectory: profile.RestoreDirectory,
		Template: profile.SeedTemplate, StaticProfiles: cfg.ProjectReleases}
}

func describeProjectDataSeedTarget(ctx context.Context, cfg collectorConfig, profile projectDataBackupProfile) (projectReleaseTarget, error) {
	source, policy, prefix, err := projectDataSeedSite(cfg, profile).Describe(ctx, profile.Project)
	return projectReleaseTarget{ProjectReleaseDescriptor: source, Action: delivery.ProjectDataSeed, SeedSHA: policy, SeedPrefix: prefix}, err
}

func prepareProjectDataSeed(ctx context.Context, cfg collectorConfig, profile projectDataBackupProfile, target projectReleaseTarget, input projectDataSeedInput) (*OperationPlan, error) {
	if !target.valid() || !input.matches(target) || profile.SeedTemplate == "" {
		return nil, ErrConflict
	}
	actual, err := describeProjectDataSeedTarget(ctx, cfg, profile)
	if err != nil || actual != target {
		return nil, errors.Join(ErrConflict, err)
	}
	seed, err := projectDataSeedSite(cfg, profile).Plan(ctx, target.Name, input.Project, input.Source)
	if err != nil || !seed.Valid() || seed.PolicySHA != target.SeedSHA || seed.HostSHA != target.HostSHA256 {
		return nil, errors.Join(ErrConflict, err)
	}
	raw, err := json.Marshal(projectReleaseManifest{Target: target, IntentSHA: seed.SHA256, PreviousState: "retired", DataSeed: &seed})
	if err != nil {
		return nil, err
	}
	p := projectReleasePlan(delivery.ProjectReleaseIntent{Name: target.Name, Version: target.Version, Action: target.Action,
		ArtifactSHA256: target.ArtifactSHA256, BaselineSHA256: seed.SHA256})
	p.Manifest = string(raw)
	p.SHA256 = p.projectReleaseFingerprint()
	if !p.valid() {
		return nil, ErrConflict
	}
	return &p, nil
}

func checkProjectDataSeedSource(ctx context.Context, tx *sql.Tx, scope identity.Scope, connector string,
	target projectReleaseTarget, ref delivery.ProjectDataSeedSource,
) error {
	op, err := readOperation(ctx, tx, scope, connector, ref.Operation)
	if errors.Is(err, ErrMissing) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	m, valid := op.Plan.projectReleaseManifest()
	if !valid || m.DataRestore == nil || op.Plan.Target != target.Name || m.Target.HostSHA256 != target.HostSHA256 ||
		op.Status != operationSucceeded || op.WriteAuthorizedAt == nil || op.Receipt == nil ||
		op.Receipt.Status != operationSucceeded || !op.Plan.acceptsReceipt(*op.Receipt) ||
		op.Plan.SHA256 != ref.PlanSHA || op.Receipt.ProjectDataRestore == nil ||
		op.Receipt.ProjectDataRestore.OperationID != ref.Operation || op.Receipt.ProjectDataRestore.TreeSHA != ref.TreeSHA {
		return ErrConflict
	}
	return nil
}

func projectDataSeedOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	m, valid := op.Plan.projectReleaseManifest()
	if !valid || m.DataSeed == nil || cfg.ProjectRegistry == "" {
		return "", false, operationError("plan", ErrInvalid)
	}
	if !execute && op.WriteAuthorizedAt == nil {
		return "", false, nil
	}
	for _, profile := range cfg.ProjectDataBackups {
		if profile.Project != op.Plan.Target || profile.SeedTemplate == "" {
			continue
		}
		var authorize operationGate
		if execute {
			if !cfg.ProjectReleaseConsole || gate == nil {
				return "", false, operationError("authorization", ErrConflict)
			}
			authorize = func(ctx context.Context) error {
				actual, err := describeProjectDataSeedTarget(ctx, cfg, profile)
				if err != nil || actual != m.Target {
					return errors.Join(ErrConflict, err)
				}
				return gate(ctx)
			}
		}
		complete, sent, err := projectDataSeedSite(cfg, profile).Execute(ctx, op.ID, op.Plan.SHA256, *m.DataSeed, authorize)
		if !execute && err == nil && !complete {
			return projectDataSeedNotPublished, false, nil
		}
		if complete {
			return projectDataSeeded, sent, err
		}
		return "", sent, err
	}
	return "", false, operationError("profile", ErrMissing)
}
