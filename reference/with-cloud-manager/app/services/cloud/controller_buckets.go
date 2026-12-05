package cloud

import (
	"context"
	"database/sql"
	"net/http"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
)

func prepareScheduledBucketSetting(ctx context.Context, db *sql.DB, task controller.Task, path string, transport http.RoundTripper) (controller.Publish, error) {
	client, err := connectScheduledPublicCloud(ctx, db, task, path, transport, &scheduledReadBudget{store: controller.NewStore(db), task: task})
	if err != nil {
		return nil, err
	}
	store := inventory.NewStore(db)
	return controller.NewStore(db).PrepareBucketSettingSweep(ctx, task, func(ctx context.Context, after string) (inventory.BucketSettingBatch, error) {
		switch task.ScheduleKind {
		case controller.BucketRetentionScheduleKind:
			return store.PrepareBucketRetentionBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketRetentionBatch)
		case controller.BucketLifecycleScheduleKind:
			return store.PrepareBucketLifecycleBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketLifecycleBatch)
		case controller.BucketReplicationScheduleKind:
			return store.PrepareBucketReplicationBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketReplicationBatch)
		case controller.BucketEncryptionScheduleKind:
			return store.PrepareBucketEncryptionBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketEncryptionBatch)
		case controller.BucketACLScheduleKind:
			return store.PrepareBucketACLBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketACLBatch)
		case controller.BucketPublicAccessBlockScheduleKind:
			return store.PrepareBucketPublicAccessBlockBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketPublicAccessBlockBatch)
		default:
			return store.PrepareBucketVersioningBatch(ctx, task.Key, task.CredentialRevision, after, client.ReadBucketVersioningBatch)
		}
	})
}
