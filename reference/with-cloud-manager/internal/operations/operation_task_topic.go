package operations

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/provider"
)

func operationTaskTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	switch op.ResourceKind {
	case provider.ObjectBucket:
		if op.Action == enableBucketPublicAccessBlock {
			return bucketPublicAccessBlockTopic, nil
		}
	case provider.DatabaseInstance:
		if op.Action == createDatabaseBackup {
			return databaseBackupTopic, nil
		}
	case provider.CacheInstance:
		if op.Action == createCacheBackup {
			return cacheBackupEnqueueTopic(ctx, tx, op)
		}
		if op.Action == recoverCacheInstance {
			return cacheRecoveryEnqueueTopic(ctx, tx, op)
		}
	case provider.DNSZone:
		return dnsEnqueueTopic(ctx, tx, op)
	case provider.LoadBalancer:
		return loadBalancerEnqueueTopic(ctx, tx, op)
	}
	return topic, nil
}
