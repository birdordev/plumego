package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

func gatewayOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	profile := siteProfile(cfg.GatewayProfiles, op.Plan, func(p delivery.GatewayProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	gateway, err := delivery.LoadGateway(profile)
	if err != nil {
		return "", false
	}
	lifecycle := op.Plan.Action
	if lifecycle == "apply" {
		lifecycle = ""
	}
	approved := delivery.GatewayIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, Lifecycle: lifecycle, ArtifactSHA256: op.Plan.ArtifactSHA256,
		BaselineSHA256: op.Plan.BaselineSHA256, SHA256: op.Plan.SHA256,
	}
	var ready, dispatched bool
	if gateway.HasManagedRetirement() {
		ready, dispatched = gateway.ExecuteRetirement(ctx, approved, execute, gate,
			func(ctx context.Context, workload delivery.GatewayRetirementWorkload, write bool, allow func(context.Context) error) (string, bool) {
				sub := op
				sub.Plan = OperationPlan{Kind: "compose", Target: workload.Project, Version: workload.Version, Action: "stop",
					SHA256: workload.SHA256, ArtifactSHA256: workload.ArtifactSHA256}
				return composeOperation(ctx, cfg, sub, write, allow)
			})
	} else {
		ready, dispatched = gateway.Execute(ctx, approved, execute, gate)
	}
	if ready {
		if lifecycle == "retire" {
			return "retired", dispatched
		}
		return "running", dispatched
	}
	return "", dispatched
}
