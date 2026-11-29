package cmdb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/inventory"
)

func (s ConsumerStore) Consume(ctx context.Context, mirror Store, key MirrorKey) (ConsumerRun, error) {
	var result ConsumerRun
	scope := []any{key.Source, key.Scope.Tenant, key.Scope.Project}
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		current, err := scanConsumerCheckpoint(tx.QueryRowContext(ctx, consumerCheckpointSQL+` FOR UPDATE`, scope...), key)
		if err != nil {
			return err
		}
		if current.Generation == 0 {
			return ErrConsumerNeedsBaseline
		}
		result.ConsumerCheckpoint = current
		// A mirror snapshot pins one complete batch; retention cleanup during the batch can still drain the original changes.
		var next Receipt
		if err := dbutil.WithTransaction(ctx, mirror.db, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}, func(source *sql.Tx) error {
			receipt, err := stageNextPublication(ctx, source, tx, key, current, scope)
			next = receipt
			return err
		}); err != nil {
			return err
		}
		if next.Generation == 0 {
			return nil
		}
		if err := applyConsumerChanges(ctx, tx, scope, next); err != nil {
			return err
		}
		result = ConsumerRun{ConsumerCheckpoint: ConsumerCheckpoint{Project: key.Scope, Source: key.Source, Generation: next.Generation,
			Count: next.Count, SourceSHA256: next.SHA256, CapturedAt: next.CapturedAt.UTC(), Mode: "incremental"}, Advanced: true}
		return advanceConsumer(ctx, tx, &result.ConsumerCheckpoint, scope)
	})
	if err != nil {
		return ConsumerRun{}, err
	}
	return result, nil
}

func stageNextPublication(ctx context.Context, source, target *sql.Tx, key MirrorKey, current ConsumerCheckpoint, scope []any) (Receipt, error) {
	matches, err := checkpointOnMirror(ctx, source, key.Scope, scope, current)
	if err != nil {
		return Receipt{}, err
	}
	if !matches {
		return Receipt{}, ErrConsumerDiverged
	}
	next, err := nextMirrorReceipt(ctx, source, key.Scope, scope, current.Generation)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, nil
	}
	if err != nil {
		return Receipt{}, err
	}
	if !next.ChangesAvailable || next.changesSHA256 == "" {
		return Receipt{}, ErrChangeGap
	}
	if next.CapturedAt.Before(current.CapturedAt) || next.Count > MaxAssets || next.Upserted > MaxAssets || next.Removed > MaxAssets {
		return Receipt{}, ErrConsumerDiverged
	}
	return next, stageConsumerChanges(ctx, source, target, scope, next)
}

func checkpointOnMirror(ctx context.Context, source *sql.Tx, project Project, scope []any, current ConsumerCheckpoint) (bool, error) {
	previous, err := scanReceipt(source.QueryRowContext(ctx, `SELECT `+receiptColumns+`
		FROM cmp_cmdb_reconciliations WHERE (source_url,tenant_id,project_id,generation)=($1,$2,$3,$4)`,
		append(scope, current.Generation)...), project)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && current.matchesReceipt(previous), err
}

func (c ConsumerCheckpoint) matchesReceipt(receipt Receipt) bool {
	return receipt.Generation == c.Generation && receipt.SHA256 == c.SourceSHA256 &&
		receipt.Count == c.Count && receipt.CapturedAt.Equal(c.CapturedAt)
}

func stageConsumerChanges(ctx context.Context, source, target *sql.Tx, scope []any, receipt Receipt) error {
	if _, err := target.ExecContext(ctx, `CREATE TEMP TABLE cmp_cmdb_consumer_stage (
		action text NOT NULL, account_id text NOT NULL, region text NOT NULL, kind text NOT NULL, asset_id text NOT NULL, asset jsonb,
		PRIMARY KEY (account_id,region,kind,asset_id)) ON COMMIT DROP`); err != nil {
		return err
	}
	var seen int64
	var size int
	digest := sha256.New()
	for q := (ChangeQuery{Limit: MaxChangePage}); ; {
		page := ChangePage{Publication: &receipt}
		if err := readMirrorChangePage(ctx, source, scope, q, &page, digest); err != nil {
			return err
		}
		seen += int64(len(page.Changes))
		if seen > receipt.Upserted+receipt.Removed {
			return ErrConsumerDiverged
		}
		for _, change := range page.Changes {
			if !validConsumerChange(change) {
				return ErrConsumerDiverged
			}
			size += len(change.Asset) + len(change.Account) + len(change.Region) + len(change.Kind) + len(change.ID)
		}
		if size > 2*maxSnapshotBytes {
			return ErrSnapshotLimit
		}
		if err := insertConsumerChanges(ctx, target, page.Changes); err != nil {
			return err
		}
		if page.NextAfterChange == "" {
			break
		}
		q.AfterChange = page.Changes[len(page.Changes)-1].Sequence
	}
	if seen != receipt.Upserted+receipt.Removed || hex.EncodeToString(digest.Sum(nil)) != receipt.changesSHA256 {
		return ErrConsumerDiverged
	}
	return nil
}

func validConsumerChange(change MirrorChange) bool {
	if change.Action == "remove" {
		return len(change.Asset) == 0
	}
	if change.Action != "upsert" || len(change.Asset) > maxLineBytes {
		return false
	}
	var asset inventory.CMDBAsset
	decoder := json.NewDecoder(bytes.NewReader(change.Asset))
	decoder.DisallowUnknownFields()
	return decoder.Decode(&asset) == nil && validAsset(asset) && coordinate(asset) == change.AssetKey
}

func insertConsumerChanges(ctx context.Context, tx *sql.Tx, changes []MirrorChange) error {
	if len(changes) == 0 {
		return nil
	}
	data, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pg_temp.cmp_cmdb_consumer_stage (action,account_id,region,kind,asset_id,asset)
		SELECT action,account,region,kind,id,asset FROM jsonb_to_recordset($1::jsonb)
		AS changes(action text, account text, region text, kind text, id text, asset jsonb)`, string(data))
	var state interface{ SQLState() string }
	if errors.As(err, &state) && state.SQLState() == "23505" {
		return ErrConsumerDiverged
	}
	return err
}

func applyConsumerChanges(ctx context.Context, tx *sql.Tx, scope []any, receipt Receipt) error {
	var upserted, removed int64
	err := tx.QueryRowContext(ctx, `WITH updated AS (
		INSERT INTO cmp_cmdb_consumer_assets AS target (source_url,tenant_id,project_id,account_id,region,kind,asset_id,asset)
		SELECT $1,$2,$3,account_id,region,kind,asset_id,asset FROM pg_temp.cmp_cmdb_consumer_stage WHERE action='upsert'
		ON CONFLICT (source_url,tenant_id,project_id,account_id,region,kind,asset_id)
		DO UPDATE SET asset=EXCLUDED.asset WHERE target.asset IS DISTINCT FROM EXCLUDED.asset
		RETURNING 1
	), removed AS (
		DELETE FROM cmp_cmdb_consumer_assets AS target USING pg_temp.cmp_cmdb_consumer_stage AS change
		WHERE (target.source_url,target.tenant_id,target.project_id)=($1,$2,$3) AND change.action='remove'
			AND (target.account_id,target.region,target.kind,target.asset_id)=(change.account_id,change.region,change.kind,change.asset_id)
		RETURNING 1
	) SELECT (SELECT count(*) FROM updated),(SELECT count(*) FROM removed)`, scope...).Scan(&upserted, &removed)
	if err == nil && (upserted != receipt.Upserted || removed != receipt.Removed) {
		return ErrConsumerDiverged
	}
	return err
}
