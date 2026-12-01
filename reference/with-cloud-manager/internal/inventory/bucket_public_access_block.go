package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const BucketPublicAccessBlockMigration = "0268_bucket_public_access_block"
const bucketPublicAccessBlockTable = "cmp_bucket_public_access_block"

type BucketPublicAccessBlockSnapshot bucketSettingSnapshot[provider.BucketPublicAccessBlock]

func MigrateBucketPublicAccessBlock(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketPublicAccessBlockMigration)
}

func (s Store) ReadBucketPublicAccessBlock(ctx context.Context, token string, query BucketSettingQuery) (BucketPublicAccessBlockSnapshot, error) {
	snapshot, err := readBucketSetting[provider.BucketPublicAccessBlock](ctx, s, token, query, bucketPublicAccessBlockTable)
	return BucketPublicAccessBlockSnapshot(snapshot), err
}

func (s Store) RefreshBucketPublicAccessBlock(ctx context.Context, key Key, id string, revision int64, reader provider.BucketPublicAccessBlockReader) error {
	return refreshBucketSetting(ctx, s, key, id, revision, bucketPublicAccessBlockTable, reader.ReadBucketPublicAccessBlock)
}

func (s Store) PrepareBucketPublicAccessBlockBatch(ctx context.Context, key Key, revision int64, after string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketPublicAccessBlock], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingBatch(ctx, s, key, revision, after, bucketPublicAccessBlockTable, read)
}
