package localruntime

import (
	"context"
	"errors"
	"time"

	"with-cloud-manager/app/delivery"
)

func (a agent) pollRetirementPreflight(ctx context.Context) error {
	token, err := a.token()
	if err != nil {
		return err
	}
	catalogCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	targets, gateways, catalogErr := retirementTargets(catalogCtx, a.config.GatewayProfiles)
	cancel()
	return pollConnectorPreflight(a, ctx, token, "retirement", targets, catalogErr, func(ctx context.Context, work RetirementPreflightInput) (*OperationPlan, error) {
		ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
		defer cancel()
		return prepareRetirementPreflight(ctx, a.config, work, gateways[work.Profile])
	})
}

func retirementTargets(ctx context.Context, paths []string) (RetirementTargets, map[string]*delivery.Gateway, error) {
	targets := make(RetirementTargets)
	gateways := make(map[string]*delivery.Gateway)
	seen := make(map[string]struct{})
	var catalogErr error
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return RetirementTargets{}, nil, errors.Join(catalogErr, err)
		}
		var profile delivery.GatewayProfile
		if err := delivery.DecodeFile(path, &profile); err != nil {
			return RetirementTargets{}, nil, errors.Join(catalogErr, err)
		}
		key := profile.Name + "/" + profile.Version
		if _, duplicate := seen[key]; duplicate {
			return RetirementTargets{}, nil, errors.Join(catalogErr, ErrConflict)
		}
		seen[key] = struct{}{}
		if !profile.ConsoleRetirementEnabled() {
			continue
		}
		gateway, err := delivery.LoadGateway(path)
		if err != nil {
			catalogErr = errors.Join(catalogErr, err)
			continue
		}
		target, err := gateway.ConsoleRetirementTarget(ctx)
		catalogErr = errors.Join(catalogErr, err)
		if target.Key() != key || !target.Valid() {
			catalogErr = errors.Join(catalogErr, ErrInvalid)
			continue
		}
		targets[key], gateways[key] = target, gateway
	}
	if !targets.valid() {
		return RetirementTargets{}, nil, errors.Join(catalogErr, ErrInvalid)
	}
	return targets, gateways, catalogErr
}

func prepareRetirementPreflight(ctx context.Context, cfg collectorConfig, work RetirementPreflightInput, g *delivery.Gateway) (*OperationPlan, error) {
	if g == nil {
		return nil, ErrMissing
	}
	gateway, workload, reclaim, err := g.SelectConsoleRetirement(work.GatewayRetirementSelection)
	if err != nil {
		return nil, errors.Join(ErrConflict, err)
	}
	if !workload.NativeLNMP {
		stop := composeStopPlanForRetirement(workload)
		state, _, _, err := composeOperation(ctx, cfg, Operation{OperationInput: OperationInput{Plan: stop}}, false, nil)
		if err != nil {
			return nil, err
		}
		if state != "running" && state != "stopped" {
			return nil, ErrConflict
		}
		if reclaim {
			state, _ := reclaimComposeRuntime(ctx, cfg, stop, false, nil)
			if state != "pending" && state != "reclaimed" {
				return nil, ErrConflict
			}
		}
	}
	intent, err := gateway.Plan(ctx)
	if err != nil {
		return nil, err
	}
	plan := operationPlanForRetirementIntent(intent)
	if !work.matchesPlan(plan) {
		return nil, ErrConflict
	}
	return &plan, nil
}

func operationPlanForRetirementIntent(intent delivery.GatewayIntent) OperationPlan {
	return OperationPlan{Kind: "site-gateway", Action: "retire", Target: intent.Name, Version: intent.Version,
		ArtifactSHA256: intent.ArtifactSHA256, BaselineSHA256: intent.BaselineSHA256, SHA256: intent.SHA256, Manifest: intent.Manifest}
}
