package cloud

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

func prepareScheduledSiteStorageClasses(ctx context.Context, db *sql.DB, task controller.Task, path string) (controller.Publish, error) {
	client, err := connectScheduledSiteSnapshotReader(ctx, db, task, path)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	return inventory.NewStore(db).PrepareClusterStorageClasses(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
}
