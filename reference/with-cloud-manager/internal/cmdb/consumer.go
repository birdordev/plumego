package cmdb

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/internal/dbschema"
)

var (
	ErrConsumerNeedsBaseline = errors.New("CMDB consumer has no baseline")
	ErrConsumerDiverged      = errors.New("CMDB consumer state and mirror publication do not agree")
)

type ConsumerStore struct{ db *sql.DB }

func NewConsumerStore(db *sql.DB) ConsumerStore { return ConsumerStore{db: db} }

func MigrateConsumer(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, "cmdb_0003_consumer", "0003_cmdb_consumer.sql"); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, "cmdb_0005_consumer_rebase", "0005_consumer_rebase.sql")
}

type ConsumerCheckpoint struct {
	Project
	Source       string    `json:"source_url"`
	Generation   int64     `json:"generation,string"`
	Count        int       `json:"count"`
	SourceSHA256 string    `json:"source_snapshot_sha256"`
	CapturedAt   time.Time `json:"captured_at"`
	AppliedAt    time.Time `json:"applied_at"`
	Mode         string    `json:"mode"`
}

type ConsumerRun struct {
	ConsumerCheckpoint
	Advanced bool `json:"advanced"`
}

const consumerCheckpointSQL = `SELECT generation,asset_count,source_digest,captured_at,applied_at,mode
	FROM cmp_cmdb_consumer_checkpoints WHERE (source_url,tenant_id,project_id)=($1,$2,$3)`

func (s ConsumerStore) Status(ctx context.Context, key MirrorKey) (ConsumerCheckpoint, error) {
	checkpoint, err := scanConsumerCheckpoint(s.db.QueryRowContext(ctx, consumerCheckpointSQL, key.Source, key.Scope.Tenant, key.Scope.Project), key)
	if err == nil && checkpoint.Generation == 0 {
		return ConsumerCheckpoint{}, ErrConsumerNeedsBaseline
	}
	return checkpoint, err
}

func scanConsumerCheckpoint(row *sql.Row, key MirrorKey) (ConsumerCheckpoint, error) {
	checkpoint := ConsumerCheckpoint{Project: key.Scope, Source: key.Source}
	var digest, mode sql.NullString
	var captured, applied sql.NullTime
	err := row.Scan(&checkpoint.Generation, &checkpoint.Count, &digest, &captured, &applied, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return ConsumerCheckpoint{}, ErrConsumerNeedsBaseline
	}
	checkpoint.SourceSHA256, checkpoint.Mode = digest.String, mode.String
	checkpoint.CapturedAt, checkpoint.AppliedAt = captured.Time.UTC(), applied.Time.UTC()
	return checkpoint, err
}

func advanceConsumer(ctx context.Context, tx *sql.Tx, checkpoint *ConsumerCheckpoint, scope []any) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cmp_cmdb_consumer_assets
		WHERE (source_url,tenant_id,project_id)=($1,$2,$3)`, scope...).Scan(&count); err != nil {
		return err
	}
	if count != checkpoint.Count {
		return ErrConsumerDiverged
	}
	err := tx.QueryRowContext(ctx, `UPDATE cmp_cmdb_consumer_checkpoints
		SET generation=$4,asset_count=$5,source_digest=$6,captured_at=$7,mode=$8,applied_at=clock_timestamp()
		WHERE (source_url,tenant_id,project_id)=($1,$2,$3) RETURNING applied_at`, append(scope,
		checkpoint.Generation, checkpoint.Count, checkpoint.SourceSHA256, checkpoint.CapturedAt, checkpoint.Mode)...).Scan(&checkpoint.AppliedAt)
	checkpoint.AppliedAt = checkpoint.AppliedAt.UTC()
	return err
}
