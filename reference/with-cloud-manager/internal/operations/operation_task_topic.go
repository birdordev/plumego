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
		if op.Action == recoverDatabaseInstance {
			var fromBackup, selected, fromFile bool
			var engine string
			if err := tx.QueryRowContext(ctx, `SELECT spec ? 'backup_id', COALESCE(spec->>'engine',''), spec ? 'database_names', spec ? 'backup_file_id'
				FROM cmp_database_recovery_intents WHERE operation_id=$1`, op.ID).Scan(&fromBackup, &engine, &selected, &fromFile); err != nil {
				return "", err
			}
			return databaseRecoveryTopic(op.AssetID, engine, fromBackup, selected, fromFile), nil
		}
		if op.Action == createDatabaseBackup {
			var vendor, engine string
			if err := tx.QueryRowContext(ctx, "SELECT provider,engine FROM cmp_database_backup_intents WHERE operation_id=$1", op.ID).Scan(&vendor, &engine); err != nil {
				return "", err
			}
			topic := databaseBackupTaskTopic(vendor, engine)
			if topic == "" {
				return "", ErrConflict
			}
			return topic, nil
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
