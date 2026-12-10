package localruntime

import "context"

func dispatchNativeContainer(ctx context.Context, cfg collectorConfig, op Operation, execute bool, beforeWrite operationGate) (string, bool) {
	profile := siteProfile(cfg.ManagedContainers, op.Plan, func(p NativeContainerProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	return nativeContainerOperation(ctx, profile, op.Plan, execute, beforeWrite)
}
