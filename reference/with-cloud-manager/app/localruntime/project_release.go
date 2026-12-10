package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

func PlanNativeProject(ctx context.Context, profile, action string) (OperationPlan, error) {
	intent, err := delivery.PlanProjectRelease(ctx, profile, action)
	if err != nil {
		return OperationPlan{}, err
	}
	return OperationPlan{Kind: projectReleaseKind, Target: intent.Name, Version: intent.Version, Action: intent.Action,
		SHA256: intent.SHA256, ArtifactSHA256: intent.ArtifactSHA256, BaselineSHA256: intent.BaselineSHA256}, nil
}

func projectReleaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	profile := siteProfile(cfg.ProjectReleases, op.Plan, func(p delivery.ProjectReleaseProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	return delivery.ExecuteProjectRelease(ctx, profile, op.ID, delivery.ProjectReleaseIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, Action: op.Plan.Action, SHA256: op.Plan.SHA256,
		ArtifactSHA256: op.Plan.ArtifactSHA256, BaselineSHA256: op.Plan.BaselineSHA256,
	}, execute, gate)
}
