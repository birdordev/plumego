package inventory

import (
	"context"
	"database/sql"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/provider"
)

const BucketLifecycleMigration = "0367_bucket_lifecycle"
const bucketLifecycleTable = "cmp_bucket_lifecycle"

type BucketLifecycleSnapshot struct {
	Summary    provider.BucketLifecycle `json:"summary"`
	ObservedAt time.Time                `json:"observed_at"`
}

func MigrateBucketLifecycle(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketLifecycleMigration)
}

func (s Store) ReadBucketLifecycle(ctx context.Context, token string, query BucketSettingQuery) (BucketLifecycleSnapshot, error) {
	snapshot, err := readBucketSettingDocument[provider.BucketLifecycle](ctx, s, token, query, bucketLifecycleTable)
	return BucketLifecycleSnapshot{Summary: snapshot.State, ObservedAt: snapshot.ObservedAt}, err
}

func (s Store) RefreshBucketLifecycle(ctx context.Context, key Key, id string, revision int64, reader provider.BucketLifecycleReader) error {
	return refreshBucketSettingDocument(ctx, s, key, id, revision, bucketLifecycleTable, reader.ReadBucketLifecycle)
}

func (s Store) PrepareBucketLifecycleBatch(ctx context.Context, key Key, revision int64, after string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketLifecycle], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingDocumentBatch(ctx, s, key, revision, after, bucketLifecycleTable, read)
}
