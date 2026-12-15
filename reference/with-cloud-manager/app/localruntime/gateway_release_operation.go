package localruntime

import (
	"context"
	"errors"

	"with-cloud-manager/app/delivery"
)

func (a agent) gatewayReleaseOperation(ctx context.Context, op Operation, execute bool, gate operationGate) (string, bool, error) {
	manifest, ok := op.Plan.gatewayReleaseManifest()
	if !ok {
		return "", false, operationError("plan", ErrInvalid)
	}
	origins := delivery.GatewayProjectOriginsSHA(manifest.ProjectOrigins)
	var rollback gatewayRollbackJournal
	var previousSHA string
	if origins != "" {
		if a.journal == nil || !protectedGatewayJournal(a.journal.root) {
			return "", false, operationError("rollback_journal", errJournal)
		}
		rollback = a.journal.gatewayRollback(a.journalScope, op)
		previous, verified, err := rollback.read()
		if err != nil {
			return "", execute, operationError("rollback_journal", err)
		}
		if !execute && verified && op.WriteAuthorizedAt != nil {
			return gatewayReleaseReverted, false, nil
		}
		if previous != "" && (execute || op.WriteAuthorizedAt == nil) {
			return "", execute, operationError("rollback_journal", ErrConflict)
		}
		previousSHA = previous
	}
	if !execute && op.Status == operationUncertain && op.WriteAuthorizedAt == nil {
		return gatewayReleaseNotDispatched, false, nil
	}
	targets, loaded, err := loadGatewayReleaseCatalog(ctx, a.config.GatewayReleaseProfiles)
	key := manifest.Target.key()
	gateway := loaded[key]
	if gateway == nil || targets[key] != manifest.Target {
		return "", false, operationError("profile", errors.Join(ErrConflict, err))
	}
	approved := delivery.GatewayIntent{Name: op.Plan.Target, Version: op.Plan.Version,
		ArtifactSHA256: op.Plan.ArtifactSHA256, BaselineSHA256: op.Plan.BaselineSHA256,
		ProjectOriginsSHA256: origins,
		SHA256:               delivery.GatewayProjectReleaseFingerprint(op.Plan.ArtifactSHA256, op.Plan.BaselineSHA256, origins)}
	if op.Plan.Action == "adopt" {
		approved.Lifecycle = op.Plan.Action
	}
	if previousSHA != "" {
		if err := gateway.ObserveProjectCutoverRollback(ctx, approved, previousSHA); err != nil {
			return "", false, operationError("cutover_rollback", err)
		}
		return gatewayReleaseReverted, false, nil
	}
	if execute {
		fresh, err := prepareGatewayRelease(ctx, gateway, manifest.Target)
		if err != nil {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
		matches, err := matchApprovedGatewayRelease(op.Plan, manifest, *fresh)
		if err != nil || !matches {
			return "", false, operationError("plan", errors.Join(ErrConflict, err))
		}
	}
	var ready, dispatched bool
	if execute && origins != "" {
		ready, dispatched, err = gateway.ExecuteProjectCutover(ctx, approved, gate, rollback.record)
	} else {
		ready, dispatched, err = gateway.Execute(ctx, approved, execute, gate)
	}
	if errors.Is(err, delivery.ErrGatewayProjectCutoverReverted) && execute && dispatched {
		return gatewayReleaseReverted, true, operationError("gateway", err)
	}
	if ready && (!execute || dispatched) {
		return "running", dispatched, operationError("gateway", err)
	}
	return "", dispatched, operationError("gateway", errors.Join(ErrConflict, err))
}
