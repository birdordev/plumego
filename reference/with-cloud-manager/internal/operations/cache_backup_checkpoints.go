package operations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

const AlibabaCacheBackupCheckpointsMigration = "0274_alibaba_cache_backup_checkpoints"

var errCacheBackupEvidenceStale = errors.New("cache backup verification window expired")

func MigrateAlibabaCacheBackupCheckpoints(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, AlibabaCacheBackupCheckpointsMigration)
}

func (s Store) readCacheBackupCheckpoints(ctx context.Context, w work) (checkpoints map[string]provider.CacheBackupJobCheckpoint, retErr error) {
	rows, err := s.db.QueryContext(ctx, `SELECT c.job_id,c.observed_at,c.files
		FROM cmp_alibaba_cache_backup_checkpoints AS c JOIN cmp_cache_backup_intents AS i USING(operation_id)
		WHERE (c.operation_id,c.request_id,c.credential_revision)=($1,$2,$3)
		  AND c.job_id=ANY(i.provider_job_ids)`, w.ID, w.cacheBackupReceipt.RequestID, w.cacheBackupCredential)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, rows.Close()) }()
	checkpoints = make(map[string]provider.CacheBackupJobCheckpoint)
	for rows.Next() {
		var job string
		var data []byte
		var checkpoint provider.CacheBackupJobCheckpoint
		if err := rows.Scan(&job, &checkpoint.ObservedAt, &data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &checkpoint.Files); err != nil {
			return nil, err
		}
		checkpoints[job] = checkpoint
	}
	return checkpoints, rows.Err()
}

func (s Store) saveCacheBackupCheckpoint(ctx context.Context, task mq.Task, w work, job string, checkpoint provider.CacheBackupJobCheckpoint) (bool, error) {
	if !slices.Contains(w.cacheBackupReceipt.JobIDs, job) {
		return false, ErrConflict
	}
	data, err := json.Marshal(checkpoint.Files)
	if err != nil {
		return false, err
	}
	var added bool
	err = pgretry.Retry(ctx, func(ctx context.Context) error {
		return s.withLease(ctx, task, func(tx *sql.Tx) error {
			current := w
			current.cacheBackupReceipt.JobIDs = nil
			if err := checkCacheBackup(ctx, tx, &current); err != nil {
				return err
			}
			if !sameCacheBackupReceipt(current, w) {
				return ErrConflict
			}
			var firstVerification bool
			err := tx.QueryRowContext(ctx, `WITH previous AS MATERIALIZED (
				SELECT EXISTS (SELECT FROM cmp_alibaba_cache_backup_checkpoints WHERE (operation_id,job_id)=($1,$2)) AS present
			), saved AS (
				INSERT INTO cmp_alibaba_cache_backup_checkpoints
				(operation_id,job_id,request_id,credential_revision,observed_at,files)
				SELECT operation_id,$2,$3,$4,$5,$6::jsonb FROM cmp_instance_operations
				WHERE operation_id=$1 AND status='observing' AND provider_request_id=$3
				ON CONFLICT (operation_id,job_id) DO UPDATE SET request_id=EXCLUDED.request_id,
				credential_revision=EXCLUDED.credential_revision,observed_at=EXCLUDED.observed_at,files=EXCLUDED.files
				RETURNING 1
			) SELECT NOT previous.present FROM previous CROSS JOIN saved`,
				w.ID, job, w.cacheBackupReceipt.RequestID, w.cacheBackupCredential, checkpoint.ObservedAt, string(data)).Scan(&firstVerification)
			if errors.Is(err, sql.ErrNoRows) {
				return mq.ErrLeaseLost
			}
			added = added || firstVerification
			return err
		})
	})
	return added, err
}
