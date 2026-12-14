package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

func gatewayOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	if op.Plan.gatewayReleaseBound() {
		return gatewayReleaseOperation(ctx, cfg, op, execute, gate)
	}
	profile := siteProfile(cfg.GatewayProfiles, op.Plan, func(p delivery.GatewayProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false, operationError("profile", ErrMissing)
	}
	lifecycle := op.Plan.Action
	if lifecycle == "apply" {
		lifecycle = ""
	}
	approved := delivery.GatewayIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, Lifecycle: lifecycle, ArtifactSHA256: op.Plan.ArtifactSHA256,
		BaselineSHA256: op.Plan.BaselineSHA256, SHA256: op.Plan.SHA256, Manifest: op.Plan.Manifest,
	}
	gateway, err := delivery.LoadGateway(profile)
	if err != nil {
		if !execute && lifecycle == "retire" && approved.Manifest != "" {
			ready, verifyErr := delivery.VerifyNativeLNMPReclamation(ctx, profile, approved)
			if ready && verifyErr == nil {
				return "retired", false, nil
			}
			err = errors.Join(err, verifyErr)
		}
		return "", false, operationError("profile", err)
	}
	if op.Plan.retirementCatalogBound() {
		manifest, err := delivery.ParseGatewayRetirementManifest(op.Plan.Manifest)
		if err != nil {
			return "", false, operationError("profile", err)
		}
		gateway, _, _, err = gateway.SelectConsoleRetirement(delivery.GatewayRetirementSelection{
			Generation: manifest.CatalogGeneration, RecoveryPoint: manifest.RecoveryPoint,
			RecoverySHA: manifest.RecoverySHA, ProtectUntil: manifest.ProtectUntil,
		})
		if err != nil {
			return "", false, operationError("profile", err)
		}
	}
	var ready, dispatched bool
	var composeErr, executionErr error
	if gateway.HasManagedRetirement() {
		ready, dispatched, executionErr = gateway.ExecuteRetirement(ctx, approved, execute, gate,
			func(ctx context.Context, workload delivery.GatewayRetirementWorkload, write bool, allow func(context.Context) error) (string, bool) {
				sub := op
				sub.Plan = composeStopPlanForRetirement(workload)
				state, sent, _, err := composeOperation(ctx, cfg, sub, write, allow)
				composeErr = errors.Join(composeErr, err)
				return state, sent
			}, func(ctx context.Context, workload delivery.GatewayRetirementWorkload, write bool, allow func(context.Context) error) (string, bool) {
				return reclaimComposeRuntime(ctx, cfg, composeStopPlanForRetirement(workload), write, allow)
			})
		executionErr = errors.Join(composeErr, executionErr)
	} else {
		ready, dispatched, executionErr = gateway.Execute(ctx, approved, execute, gate)
	}
	if ready {
		if lifecycle == "retire" {
			return "retired", dispatched, executionErr
		}
		return "running", dispatched, executionErr
	}
	return "", dispatched, executionErr
}

func composeStopPlanForRetirement(workload delivery.GatewayRetirementWorkload) OperationPlan {
	return OperationPlan{Kind: "compose", Action: "stop", Target: workload.Project, Version: workload.Version,
		SHA256: workload.SHA256, ArtifactSHA256: workload.ArtifactSHA256}
}
