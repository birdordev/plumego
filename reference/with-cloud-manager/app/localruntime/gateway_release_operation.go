package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

func gatewayReleaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	manifest, ok := op.Plan.gatewayReleaseManifest()
	if !ok {
		return "", false, operationError("plan", ErrInvalid)
	}
	if !execute && op.Status == operationUncertain && op.WriteAuthorizedAt == nil {
		return gatewayReleaseNotDispatched, false, nil
	}
	targets, loaded, err := loadGatewayReleaseCatalog(ctx, cfg.GatewayReleaseProfiles)
	key := manifest.Target.key()
	gateway := loaded[key]
	if gateway == nil || targets[key] != manifest.Target {
		return "", false, operationError("profile", errors.Join(ErrConflict, err))
	}
	origins := delivery.GatewayProjectOriginsSHA(manifest.ProjectOrigins)
	approved := delivery.GatewayIntent{Name: op.Plan.Target, Version: op.Plan.Version,
		ArtifactSHA256: op.Plan.ArtifactSHA256, BaselineSHA256: op.Plan.BaselineSHA256,
		ProjectOriginsSHA256: origins,
		SHA256:               delivery.GatewayProjectReleaseFingerprint(op.Plan.ArtifactSHA256, op.Plan.BaselineSHA256, origins)}
	if execute {
		fresh, err := prepareGatewayRelease(ctx, gateway, manifest.Target)
		if err != nil || *fresh != op.Plan {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
	}
	ready, dispatched, err := gateway.Execute(ctx, approved, execute, gate)
	if errors.Is(err, delivery.ErrGatewayProjectCutoverReverted) && execute && dispatched {
		return gatewayReleaseReverted, true, operationError("gateway", err)
	}
	if ready && (!execute || dispatched) {
		return "running", dispatched, operationError("gateway", err)
	}
	return "", dispatched, operationError("gateway", errors.Join(ErrConflict, err))
}
