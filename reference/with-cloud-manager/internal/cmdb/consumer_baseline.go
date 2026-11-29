package cmdb

import (
	"context"
	"database/sql"
	"errors"
	"io"

	dbutil "github.com/birdordev/plumego/store/db"
)

var ErrConsumerRestoreMirror = errors.New("CLOUD_MANAGER_CMDB_DATABASE_URL is required to restore an existing CMDB consumer")

// Restore can establish the first baseline offline; when a checkpoint already exists it
// reconciles the new baseline against the online mirror.
func (s ConsumerStore) Restore(ctx context.Context, mirror Store, key MirrorKey, input io.Reader) (ConsumerCheckpoint, error) {
	var result ConsumerCheckpoint
	scope := []any{key.Source, key.Scope.Tenant, key.Scope.Project}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		manifest, summary, err := stageSnapshot(ctx, tx, key.Scope, input, key.validBaseline)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_cmdb_consumer_checkpoints (source_url,tenant_id,project_id)
			VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, scope...); err != nil {
			return err
		}
		current, err := scanConsumerCheckpoint(tx.QueryRowContext(ctx, consumerCheckpointSQL+` FOR UPDATE`, scope...), key)
		if err != nil {
			return err
		}
		next := baselineCheckpoint(key, manifest, summary)
		if next.Generation < current.Generation || next.CapturedAt.Before(current.CapturedAt) {
			return ErrStaleSnapshot
		}
		if next.Generation == current.Generation && (next.SourceSHA256 != current.SourceSHA256 ||
			next.Count != current.Count || !next.CapturedAt.Equal(current.CapturedAt)) {
			return ErrConsumerDiverged
		}
		if current.Generation != 0 {
			if err := verifyRestoreBaseline(ctx, mirror, key, scope, current, next, summary); err != nil {
				return err
			}
		}
		changed, err := replaceConsumerBaseline(ctx, tx, scope)
		if err != nil {
			return err
		}
		if !changed && next.Generation == current.Generation {
			result = current
			return nil
		}
		result = next
		return advanceConsumer(ctx, tx, &result, scope)
	})
	if err != nil {
		return ConsumerCheckpoint{}, err
	}
	return result, nil
}

func verifyRestoreBaseline(ctx context.Context, mirror Store, key MirrorKey, scope []any, current, next ConsumerCheckpoint, summary Summary) error {
	if mirror.db == nil {
		return ErrConsumerRestoreMirror
	}
	return dbutil.WithTransaction(ctx, mirror.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(tx *sql.Tx) error {
		matches, err := checkpointOnMirror(ctx, tx, key.Scope, scope, current)
		if err != nil {
			return err
		}
		if !matches {
			return ErrConsumerDiverged
		}
		matches, err = matchesLiveBaseline(ctx, tx, key, scope, next, summary)
		if err == nil && !matches {
			return ErrConsumerDiverged
		}
		return err
	})
}

func matchesLiveBaseline(ctx context.Context, tx *sql.Tx, key MirrorKey, scope []any, next ConsumerCheckpoint, summary Summary) (bool, error) {
	receipt, err := currentMirrorReceipt(ctx, tx, key.Scope, scope)
	if err != nil {
		return false, err
	}
	if !next.matchesReceipt(receipt) {
		return false, nil
	}
	writer := NewSnapshotWriter(io.Discard, key.Scope)
	if err := writeMirrorBaseline(ctx, tx, key, scope, receipt, writer); err != nil {
		return false, err
	}
	return writer.summary() == summary, nil
}

func baselineCheckpoint(key MirrorKey, manifest Manifest, summary Summary) ConsumerCheckpoint {
	return ConsumerCheckpoint{Project: key.Scope, Source: key.Source, Generation: manifest.Mirror.Generation,
		Count: summary.Count, SourceSHA256: manifest.Mirror.SourceSnapshotSHA256, CapturedAt: manifest.CapturedAt.UTC(), Mode: "baseline"}
}

func replaceConsumerBaseline(ctx context.Context, tx *sql.Tx, scope []any) (bool, error) {
	var changed bool
	err := tx.QueryRowContext(ctx, `WITH updated AS (
		INSERT INTO cmp_cmdb_consumer_assets AS target (source_url,tenant_id,project_id,account_id,region,kind,asset_id,asset)
		SELECT $1,$2,$3,account_id,region,kind,asset_id,asset FROM pg_temp.cmp_cmdb_stage
		ON CONFLICT (source_url,tenant_id,project_id,account_id,region,kind,asset_id)
		DO UPDATE SET asset=EXCLUDED.asset WHERE target.asset IS DISTINCT FROM EXCLUDED.asset
		RETURNING 1
	), removed AS (
		DELETE FROM cmp_cmdb_consumer_assets AS mirrored WHERE `+missingStagedAsset+` RETURNING 1
	) SELECT EXISTS (SELECT 1 FROM updated) OR EXISTS (SELECT 1 FROM removed)`, scope...).Scan(&changed)
	return changed, err
}
