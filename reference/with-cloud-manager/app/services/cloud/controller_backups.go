package cloud

import (
	"context"
	"database/sql"
	"net/http"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

func prepareScheduledBackupObservation(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) (controller.Publish, error) {
	client, err := connectScheduledPublicCloud(ctx, db, task, path, transport, &scheduledReadBudget{store: controller.NewStore(db), task: task})
	if err != nil {
		return nil, err
	}
	store := inventory.NewStore(db)
	switch task.ScheduleKind {
	case controller.CacheBackupScheduleKind:
		return store.PrepareCacheBackups(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
	case controller.DatabaseBackupScheduleKind:
		return store.PrepareDatabaseBackups(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
	default:
		return store.PrepareDatabaseRestoreWindows(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
	}
}
