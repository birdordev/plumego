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
	ready, dispatched := gateway.Execute(ctx, delivery.GatewayIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, Lifecycle: lifecycle, ArtifactSHA256: op.Plan.ArtifactSHA256,
		BaselineSHA256: op.Plan.BaselineSHA256, SHA256: op.Plan.SHA256,
	}, execute, gate)
	if ready {
		if lifecycle == "retire" {
			return "retired", dispatched
		}
		return "running", dispatched
	}
	return "", dispatched
}
