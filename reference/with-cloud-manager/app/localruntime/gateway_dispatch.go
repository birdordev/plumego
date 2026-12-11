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
				sub.Plan = composeStopPlanForRetirement(workload)
				return composeOperation(ctx, cfg, sub, write, allow)
			}, func(ctx context.Context, workload delivery.GatewayRetirementWorkload, write bool, allow func(context.Context) error) (string, bool) {
				return reclaimComposeRuntime(ctx, cfg, composeStopPlanForRetirement(workload), write, allow)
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

func composeStopPlanForRetirement(workload delivery.GatewayRetirementWorkload) OperationPlan {
	return OperationPlan{Kind: "compose", Action: "stop", Target: workload.Project, Version: workload.Version,
		SHA256: workload.SHA256, ArtifactSHA256: workload.ArtifactSHA256}
}
