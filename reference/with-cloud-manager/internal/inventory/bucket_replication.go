package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const BucketReplicationMigration = "0364_bucket_replication"
const bucketReplicationTable = "cmp_bucket_replication"

type BucketReplicationSnapshot bucketSettingSnapshot[provider.BucketReplication]

func MigrateBucketReplication(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketReplicationMigration)
}

func (s Store) ReadBucketReplication(ctx context.Context, token string, query BucketSettingQuery) (BucketReplicationSnapshot, error) {
	snapshot, err := readBucketSetting[provider.BucketReplication](ctx, s, token, query, bucketReplicationTable)
	return BucketReplicationSnapshot(snapshot), err
}

func (s Store) RefreshBucketReplication(ctx context.Context, key Key, id string, revision int64, reader provider.BucketReplicationReader) error {
	return refreshBucketSetting(ctx, s, key, id, revision, bucketReplicationTable, reader.ReadBucketReplication)
}

func (s Store) PrepareBucketReplicationBatch(ctx context.Context, key Key, revision int64, after string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketReplication], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingBatch(ctx, s, key, revision, after, bucketReplicationTable, read)
}
