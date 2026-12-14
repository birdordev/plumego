package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

func siteServiceOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool, error) {
	if op.Plan.hostServiceBound() {
		if !execute && op.WriteAuthorizedAt == nil {
			return serviceNotDispatched, false, nil
		}
		card, err := linuxHardwareIdentity()
		if err != nil || "linux-host:"+card != op.Plan.Resource ||
			execute && (!cfg.ServiceConsole || cfg.LinuxHost == nil || cfg.LinuxHost.SystemUUID != card || gate == nil) {
			return "", false, operationError("host_service_binding", ErrConflict)
		}
	}
	profile := siteProfile(cfg.ServiceProfiles, op.Plan, func(p delivery.ServiceProfile) (string, string) {
		if op.Plan.hostServiceBound() && p.Unit != op.Plan.Source {
			return "", ""
		}
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false, operationError("host_service_profile", ErrMissing)
	}
	state, written, err := delivery.ExecuteService(ctx, profile, delivery.ServiceIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, Action: op.Plan.Action, SHA256: op.Plan.SHA256,
		ArtifactSHA256: op.Plan.ArtifactSHA256, BaselineSHA256: op.Plan.BaselineSHA256,
	}, op.Plan.hostServiceBound(), execute, gate)
	return state, written, operationError("host_service_execution", err)
}
