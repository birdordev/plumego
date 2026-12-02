package operations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const CacheBackupCreationMigration = "0271_cache_backup_creation"
const createCacheBackup = "create-cache-backup"
const cacheBackupTopic = "cmp.cache-backup.v1"

type CacheBackupInput struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	AssetID string `json:"asset_id"`
}

type CacheBackupView struct {
	BackupID          string `json:"backup_id,omitempty"`
	OwnershipRevision int64  `json:"ownership_revision"`
}

func MigrateCacheBackupCreation(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, CacheBackupCreationMigration)
}

func (s Store) SubmitCacheBackup(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input CacheBackupInput) (Operation, error) {
	if !provider.ValidHuaweiCacheBackupID(input.AssetID) {
		return Operation{}, ErrInvalid
	}
	data, err := json.Marshal(struct {
		CacheBackupInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(createCacheBackup+"\x00"), data...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.CacheInstance,
		input.Account, input.Region, input.AssetID, createCacheBackup, "", digest,
		func(ctx context.Context, tx *sql.Tx, _ identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if err := checkCacheBackupTarget(ctx, tx, target, input.AssetID); err != nil {
				return nil, err
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_cache_backup_intents(operation_id,marker)
					VALUES ($1,$2)`, id, "cmp-backup-"+rand.Text())
				return err
			}, nil
		})
}

func checkCacheBackupTarget(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, id string) error {
	_, product, err := inventory.CacheMutationTarget(ctx, tx, target, id)
	if err != nil {
		return err
	}
	if target.Provider != provider.HuaweiECS || product != provider.HuaweiDCS || !provider.ValidHuaweiCacheBackupID(id) {
		return ErrInvalid
	}
	return nil
}

func checkCacheBackup(ctx context.Context, tx *sql.Tx, w *work) error {
	if w.queueTopic != "" && w.queueTopic != cacheBackupTopic {
		return ErrConflict
	}
	var scopeID int64
	var storedStatus string
	var observer creationObserver
	var dispatched sql.NullTime
	w.cacheBackup.ID = w.AssetID
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,o.status,i.marker,i.observation_reviewer,i.observation_membership_revision,
		i.observation_credential_revision,(SELECT recorded_at FROM cmp_instance_operation_events WHERE (operation_id,status)=(o.operation_id,'applying')
			ORDER BY event_id LIMIT 1)
		FROM cmp_cache_backup_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1`, w.ID).Scan(&scopeID, &storedStatus, &w.cacheBackup.Marker, &observer.principal, &observer.membership, &observer.credential, &dispatched)
	if err != nil {
		return err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.CacheInstance)
	if err != nil {
		return err
	}
	if !w.cacheBackup.Valid() || (!beforeWrite && !dispatched.Valid) || (beforeWrite && dispatched.Valid && storedStatus != "applying") {
		return ErrConflict
	}
	w.cacheBackupDispatchedAt = dispatched.Time
	return checkCacheBackupTarget(ctx, tx, target, w.AssetID)
}

func (s Store) processCacheBackup(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	scope.Kind = provider.CacheInstance
	creator, ok := client.(provider.CacheBackupCreator)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	if w.Status == "queued" {
		apply, err := creator.PrepareCacheBackup(ctx, scope, w.cacheBackup)
		return s.dispatchSingleMutation(ctx, task, w, apply, err, "cache_backup")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	status, backupID, err := creator.ObserveCacheBackup(ctx, scope, w.cacheBackup, w.cacheBackupDispatchedAt, w.ProviderRequestID)
	if err == nil && status == provider.ActionSucceeded {
		return false, s.confirmCacheBackup(ctx, task, w, backupID)
	}
	if err == nil && status == provider.ActionFailed {
		return false, s.transition(ctx, task, w.Status, "failed", "cache_backup_failed", "")
	}
	if task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) ||
		provider.IsFailure(err, provider.Unauthorized) || provider.IsFailure(err, provider.PreconditionFailed) || provider.IsFailure(err, provider.Unsupported) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "cache_backup_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmCacheBackup(ctx context.Context, task mq.Task, w work, backupID string) error {
	if !provider.ValidHuaweiCacheBackupID(backupID) || (w.ProviderRequestID != "" && w.ProviderRequestID != backupID) {
		return s.transition(ctx, task, w.Status, "needs_review", "cache_backup_requires_evidence", "")
	}
	const reason = "cache_backup_observed"
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		if err := checkCacheBackup(ctx, tx, &w); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE cmp_cache_backup_intents SET backup_id=$2 WHERE operation_id=$1", w.ID, backupID); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
