package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

func siteServiceOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	profile := siteProfile(cfg.ServiceProfiles, op.Plan, func(p delivery.ServiceProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	return delivery.ExecuteService(ctx, profile, delivery.ServiceIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, Action: op.Plan.Action, SHA256: op.Plan.SHA256,
		ArtifactSHA256: op.Plan.ArtifactSHA256, BaselineSHA256: op.Plan.BaselineSHA256,
	}, execute, gate)
}
