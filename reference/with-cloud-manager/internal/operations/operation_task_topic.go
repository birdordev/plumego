package operations

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/provider"
)

func operationTaskTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	switch op.ResourceKind {
	case provider.KubernetesCluster:
		if op.Action == restartWorkload {
			return workloadRestartTopic, nil
		}
	case provider.ObjectBucket:
		if op.Action == enableBucketPublicAccessBlock {
			return bucketPublicAccessBlockTopic, nil
		}
	case provider.DatabaseInstance:
		if op.Action == recoverDatabaseInstance {
			var spec []byte
			if err := tx.QueryRowContext(ctx, `SELECT spec FROM cmp_database_recovery_intents WHERE operation_id=$1`, op.ID).Scan(&spec); err != nil {
				return "", err
			}
			var recovery provider.DatabaseRecovery
			if err := json.Unmarshal(spec, &recovery); err != nil {
				return "", err
			}
			return databaseRecoveryTopic(op.AssetID, recovery), nil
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
