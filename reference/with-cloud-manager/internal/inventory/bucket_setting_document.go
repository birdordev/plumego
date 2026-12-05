package inventory

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/provider"
)

type bucketSettingDocument[T bucketSettingValue] struct{ state T }

func (d bucketSettingDocument[T]) Valid() bool {
	return d.state.Valid()
}

func (d bucketSettingDocument[T]) Value() (driver.Value, error) {
	raw, err := json.Marshal(d.state)
	if err != nil {
		return nil, err
	}
	return string(raw), nil
}

func (d *bucketSettingDocument[T]) Scan(value any) error {
	var raw []byte
	switch value := value.(type) {
	case []byte:
		raw = value
	case string:
		raw = []byte(value)
	default:
		return errors.New("invalid bucket setting document storage type")
	}
	var state T
	if err := json.Unmarshal(raw, &state); err != nil || !state.Valid() {
		return errors.New("invalid bucket setting document")
	}
	d.state = state
	return nil
}

func readBucketSettingDocument[T bucketSettingValue](ctx context.Context, s Store, token string,
	query BucketSettingQuery, table string,
) (bucketSettingSnapshot[T], error) {
	snapshot, err := readBucketSetting[bucketSettingDocument[T]](ctx, s, token, query, table)
	return bucketSettingSnapshot[T]{State: snapshot.State.state, ObservedAt: snapshot.ObservedAt}, err
}

func refreshBucketSettingDocument[T bucketSettingValue](ctx context.Context, s Store, key Key, id string, revision int64, table string,
	read func(context.Context, provider.Scope, string, string) (T, error),
) error {
	return refreshBucketSetting(ctx, s, key, id, revision, table,
		func(ctx context.Context, scope provider.Scope, id, location string) (bucketSettingDocument[T], error) {
			state, err := read(ctx, scope, id, location)
			return bucketSettingDocument[T]{state: state}, err
		})
}

func prepareBucketSettingDocumentBatch[T bucketSettingValue](ctx context.Context, s Store, key Key, revision int64, after, table string,
	read func(context.Context, provider.Scope, []provider.BucketSettingTarget) ([]provider.BucketSettingResult[T], error),
) (BucketSettingBatch, error) {
	return prepareBucketSettingBatch(ctx, s, key, revision, after, table,
		func(ctx context.Context, scope provider.Scope, targets []provider.BucketSettingTarget) ([]provider.BucketSettingResult[bucketSettingDocument[T]], error) {
			results, err := read(ctx, scope, targets)
			documents := make([]provider.BucketSettingResult[bucketSettingDocument[T]], len(results))
			for i, result := range results {
				documents[i] = provider.BucketSettingResult[bucketSettingDocument[T]]{
					State: bucketSettingDocument[T]{state: result.State}, Err: result.Err,
				}
			}
			return documents, err
		})
}
