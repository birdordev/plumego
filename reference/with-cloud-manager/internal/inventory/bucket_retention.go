package inventory

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const BucketRetentionMigration = "0368_bucket_retention"
const bucketRetentionTable = "cmp_bucket_retention"

type BucketRetentionSnapshot struct {
	Retention  provider.BucketRetention `json:"retention"`
	ObservedAt time.Time                `json:"observed_at"`
}

func MigrateBucketRetention(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketRetentionMigration)
}

func (s Store) ReadBucketRetention(ctx context.Context, token string, query BucketSettingQuery) (BucketRetentionSnapshot, error) {
	snapshot, err := readBucketSettingDocument[provider.BucketRetention](ctx, s, token, query, bucketRetentionTable)
	return BucketRetentionSnapshot{Retention: snapshot.State, ObservedAt: snapshot.ObservedAt}, err
}

func (s Store) RefreshBucketRetention(ctx context.Context, key Key, id string, revision int64, reader provider.BucketRetentionReader) error {
	return refreshBucketSettingDocument(ctx, s, key, id, revision, bucketRetentionTable, reader.ReadBucketRetention)
}

func (s Store) PrepareBucketRetentionBatch(ctx context.Context, key Key, revision int64, after string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketRetention], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingDocumentBatch(ctx, s, key, revision, after, bucketRetentionTable, read)
}
