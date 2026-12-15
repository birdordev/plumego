package localruntime

import (
	"context"
	"errors"
	"path/filepath"

	"with-cloud-manager/app/delivery"
)

func PlanNativeProject(ctx context.Context, profile, action string) (OperationPlan, error) {
	intent, err := delivery.PlanProjectRelease(ctx, profile, action)
	if err != nil {
		return OperationPlan{}, err
	}
	return projectReleasePlan(intent), nil
}

func projectReleasePlan(intent delivery.ProjectReleaseIntent) OperationPlan {
	return OperationPlan{Kind: projectReleaseKind, Target: intent.Name, Version: intent.Version, Action: intent.Action,
		SHA256: intent.SHA256, ArtifactSHA256: intent.ArtifactSHA256, BaselineSHA256: intent.BaselineSHA256}
}

func projectReleaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	plan := op.Plan
	if plan.Action == projectRegistrationAction {
		return projectRegistrationOperation(ctx, cfg, op, execute, gate)
	}
	if plan.Action == delivery.ProjectDataSeed {
		return projectDataSeedOperation(ctx, cfg, op, execute, gate)
	}
	if plan.Action == delivery.ProjectDataReclaim {
		return projectDataReclaimOperation(ctx, cfg, op, execute, gate)
	}
	if plan.Action == delivery.ProjectReclaim {
		return projectReclaimOperation(ctx, cfg, op, execute, gate)
	}
	paths, err := cfg.projectReleasePaths()
	if err != nil {
		return "", false, operationError("profile", err)
	}
	profile, err := findProjectReleaseProfile(paths, plan)
	if err != nil {
		return "", false, operationError("profile", err)
	}
	intentSHA := plan.SHA256
	var limits delivery.ProjectResourceLimits
	var limitFragment string
	if plan.projectReleaseBound() {
		manifest, valid := plan.projectReleaseManifest()
		if !valid {
			return "", false, operationError("plan", ErrInvalid)
		}
		intentSHA = manifest.IntentSHA
		if manifest.Edit != nil {
			limits = manifest.Edit.Limits
			limitFragment = manifest.Edit.FragmentSHA256
		}
		if execute {
			if gate == nil || !cfg.ProjectReleaseConsole {
				return "", false, operationError("authorization", ErrConflict)
			}
			authorize := gate
			gate = func(ctx context.Context) error {
				candidate, err := delivery.DescribeProjectRelease(profile)
				if err != nil || candidate != manifest.Target.ProjectReleaseDescriptor {
					return errors.Join(ErrConflict, err)
				}
				return authorize(ctx)
			}
		}
	}
	run := delivery.ExecuteProjectRelease
	if plan.Action == delivery.ProjectRetire {
		if !plan.projectReleaseBound() || cfg.ProjectRegistry == "" || filepath.Dir(profile) != cfg.ProjectRegistry {
			return "", false, operationError("plan", ErrInvalid)
		}
		if !execute && op.WriteAuthorizedAt == nil {
			return "", false, nil
		}
		run = delivery.ExecuteProjectRetirement
	} else if delivery.ProjectServiceAction(plan.Action) {
		if !plan.projectReleaseBound() {
			return "", false, operationError("plan", ErrInvalid)
		}
		run = delivery.ExecuteProjectControl
	}
	return run(ctx, profile, op.ID, delivery.ProjectReleaseIntent{
		Name: plan.Target, Version: plan.Version, Action: plan.Action, SHA256: intentSHA,
		ArtifactSHA256: plan.ArtifactSHA256, BaselineSHA256: plan.BaselineSHA256, Limits: limits, LimitFragmentSHA256: limitFragment,
	}, execute, gate)
}

func findProjectReleaseProfile(paths []string, plan OperationPlan) (string, error) {
	var selected string
	for _, path := range paths {
		var profile delivery.ProjectReleaseProfile
		if err := delivery.DecodeFile(path, &profile); err != nil {
			return "", err
		}
		if profile.Name != plan.Target || profile.Version != plan.Version {
			continue
		}
		if selected != "" {
			return "", ErrConflict
		}
		selected = path
	}
	if selected == "" {
		return "", ErrMissing
	}
	return selected, nil
}
