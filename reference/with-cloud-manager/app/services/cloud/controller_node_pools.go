package cloud

import (
	"context"
	"database/sql"
	"net/http"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

func prepareScheduledNodePools(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) (controller.Publish, error) {
	client, err := connectScheduledPublicCloud(ctx, db, task, path, transport, &scheduledReadBudget{store: controller.NewStore(db), task: task})
	if err != nil {
		return nil, err
	}
	return inventory.NewStore(db).PrepareClusterNodePools(ctx, task.Key, task.TargetID, task.CredentialRevision, client)
}
