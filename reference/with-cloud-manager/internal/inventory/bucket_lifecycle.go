package inventory

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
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

type bucketLifecycleDocument provider.BucketLifecycle

func (d bucketLifecycleDocument) Valid() bool {
	return provider.BucketLifecycle(d).Valid()
}

func (d bucketLifecycleDocument) Value() (driver.Value, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func (d *bucketLifecycleDocument) Scan(value any) error {
	var raw []byte
	switch value := value.(type) {
	case []byte:
		raw = value
	case string:
		raw = []byte(value)
	default:
		return errors.New("invalid bucket lifecycle storage type")
	}
	var document bucketLifecycleDocument
	if err := json.Unmarshal(raw, &document); err != nil || !document.Valid() {
		return errors.New("invalid bucket lifecycle observation")
	}
	*d = document
	return nil
}

func MigrateBucketLifecycle(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, BucketLifecycleMigration)
}

func (s Store) ReadBucketLifecycle(ctx context.Context, token string, query BucketSettingQuery) (BucketLifecycleSnapshot, error) {
	snapshot, err := readBucketSetting[bucketLifecycleDocument](ctx, s, token, query, bucketLifecycleTable)
	return BucketLifecycleSnapshot{Summary: provider.BucketLifecycle(snapshot.State), ObservedAt: snapshot.ObservedAt}, err
}

func (s Store) RefreshBucketLifecycle(ctx context.Context, key Key, id string, revision int64, reader provider.BucketLifecycleReader) error {
	return refreshBucketSetting(ctx, s, key, id, revision, bucketLifecycleTable,
		func(ctx context.Context, scope provider.Scope, id, location string) (bucketLifecycleDocument, error) {
			summary, err := reader.ReadBucketLifecycle(ctx, scope, id, location)
			return bucketLifecycleDocument(summary), err
		})
}

func (s Store) PrepareBucketLifecycleBatch(ctx context.Context, key Key, revision int64, after string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[provider.BucketLifecycle], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingBatch(ctx, s, key, revision, after, bucketLifecycleTable,
		func(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[bucketLifecycleDocument], error) {
			results, err := read(ctx, scope, targets)
			documents := make([]provider.BucketSettingResult[bucketLifecycleDocument], len(results))
			for i, result := range results {
				documents[i] = provider.BucketSettingResult[bucketLifecycleDocument]{State: bucketLifecycleDocument(result.State), Err: result.Err}
			}
			return documents, err
		})
}
