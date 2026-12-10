package localruntime

import (
	"context"

	"with-cloud-manager/app/delivery"
)

func databaseOperation(ctx context.Context, cfg collectorConfig, op Operation, execute bool, gate operationGate) (string, bool) {
	profile := siteProfile(cfg.DatabaseProfiles, op.Plan, func(p delivery.DatabaseProfile) (string, string) {
		return p.Name, p.Version
	})
	if profile == "" {
		return "", false
	}
	restore := delivery.RestoreDatabase
	switch op.Plan.Kind {
	case "site-postgres-stream-restore":
		restore = delivery.RestorePostgresStream
	case "site-mysql-restore":
		restore = delivery.RestoreMySQL
	}
	restored, dispatched := restore(ctx, profile, delivery.RestoreIntent{
		Name: op.Plan.Target, Version: op.Plan.Version, ArtifactSHA256: op.Plan.ArtifactSHA256,
		BaselineSHA256: op.Plan.BaselineSHA256, SHA256: op.Plan.SHA256,
	}, execute, gate)
	if restored {
		return "restored", dispatched
	}
	return "", dispatched
}
