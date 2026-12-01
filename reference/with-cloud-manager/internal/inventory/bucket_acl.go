package inventory

import (
	"context"
	"database/sql"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const BucketACLMigration = "0267_bucket_acl"
const bucketACLTable = "cmp_bucket_acl"

type BucketACLSnapshot bucketSettingSnapshot[provider.BucketACL]

func MigrateBucketACL(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketACLMigration)
}

func (s Store) ReadBucketACL(ctx context.Context, token string, query BucketSettingQuery) (BucketACLSnapshot, error) {
	snapshot, err := readBucketSetting[provider.BucketACL](ctx, s, token, query, bucketACLTable)
	return BucketACLSnapshot(snapshot), err
}

func (s Store) RefreshBucketACL(ctx context.Context, key Key, id string, revision int64, reader provider.BucketACLReader) error {
	return refreshBucketSetting(ctx, s, key, id, revision, bucketACLTable, reader.ReadBucketACL)
}

func (s Store) PrepareBucketACLBatch(ctx context.Context, key Key, revision int64, after string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketACL], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingBatch(ctx, s, key, revision, after, bucketACLTable, read)
}
