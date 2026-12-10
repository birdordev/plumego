package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

func siteFileOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	profile := siteProfile(cfg.FileProfiles, op.Plan, func(p delivery.FilesProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	ready, dispatched := delivery.PublishSiteFile(ctx, profile, delivery.FileIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, SHA256: op.Plan.SHA256,
		ArtifactSHA256: op.Plan.ArtifactSHA256,
	}, execute, gate)
	if ready {
		return "published", dispatched
	}
	return "", dispatched
}
