package operations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const CacheBackupCreationMigration = "0271_cache_backup_creation"
const TencentCacheBackupMigration = "0272_tencent_cache_backup_creation"
const AlibabaCacheBackupMigration = "0273_alibaba_cache_backup_creation"
const createCacheBackup = "create-cache-backup"
const cacheBackupTopic = "cmp.cache-backup.v1"
const tencentCacheBackupTopic = "cmp.cache-backup.tencent.v1"
const alibabaCacheBackupTopic = "cmp.cache-backup.alibaba.v1"

type CacheBackupInput struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	AssetID string `json:"asset_id"`
}

type CacheBackupView struct {
	BackupID          string   `json:"backup_id,omitempty"`
	BackupFileIDs     []string `json:"backup_file_ids,omitempty"`
	ProviderJobIDs    []string `json:"provider_job_ids,omitempty"`
	OwnershipRevision int64    `json:"ownership_revision"`
}

func MigrateCacheBackupCreation(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, CacheBackupCreationMigration)
}

func MigrateTencentCacheBackup(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentCacheBackupMigration)
}

func MigrateAlibabaCacheBackup(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, AlibabaCacheBackupMigration)
}

func cacheBackupTaskTopic(vendor string) string {
	switch vendor {
	case provider.HuaweiECS:
		return cacheBackupTopic
	case provider.TencentCVM:
		return tencentCacheBackupTopic
	case provider.AlibabaECS:
		return alibabaCacheBackupTopic
	default:
		return ""
	}
}

func cacheBackupEnqueueTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	var vendor string
	if err := tx.QueryRowContext(ctx, "SELECT provider FROM cmp_cache_backup_intents WHERE operation_id=$1", op.ID).Scan(&vendor); err != nil {
		return "", err
	}
	topic := cacheBackupTaskTopic(vendor)
	if topic == "" {
		return "", ErrConflict
	}
	return topic, nil
}

func (s Store) SubmitCacheBackup(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input CacheBackupInput) (Operation, error) {
	if !provider.ValidCacheBackupSource(provider.HuaweiECS, input.AssetID) && !provider.ValidCacheBackupSource(provider.TencentCVM, input.AssetID) &&
		!provider.ValidCacheBackupSource(provider.AlibabaECS, input.AssetID) {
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
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_cache_backup_intents(operation_id,marker,provider)
					VALUES ($1,$2,$3)`, id, "cmp-backup-"+rand.Text(), target.Provider)
				return err
			}, nil
		})
}

func checkCacheBackupTarget(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, id string) error {
	_, product, err := inventory.CacheMutationTarget(ctx, tx, target, id)
	if err != nil {
		return err
	}
	if cacheBackupTaskTopic(target.Provider) == "" ||
		!provider.ValidCacheBackupSource(target.Provider, id) ||
		!provider.ValidCacheBackupTarget(target.Provider, id, provider.CacheDetails{Product: product, Engine: "redis"}) {
		return ErrInvalid
	}
	return nil
}

func checkCacheBackup(ctx context.Context, tx *sql.Tx, w *work) error {
	var scopeID int64
	var storedStatus string
	var observer creationObserver
	var dispatched sql.NullTime
	var jobs []byte
	w.cacheBackup.ID = w.AssetID
	w.cacheBackupReceipt.RequestID = w.ProviderRequestID
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,o.status,i.marker,i.provider,i.observation_reviewer,i.observation_membership_revision,
		i.observation_credential_revision,to_jsonb(i.provider_job_ids),i.provider_variant,
		(SELECT recorded_at FROM cmp_instance_operation_events WHERE (operation_id,status)=(o.operation_id,'applying')
			ORDER BY event_id LIMIT 1)
		FROM cmp_cache_backup_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1`, w.ID).Scan(&scopeID, &storedStatus, &w.cacheBackup.Marker, &w.cacheBackupProvider, &observer.principal, &observer.membership,
		&observer.credential, &jobs, &w.cacheBackupReceipt.Variant, &dispatched)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(jobs, &w.cacheBackupReceipt.JobIDs); err != nil {
		return err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.CacheInstance)
	if err != nil {
		return err
	}
	if target.Provider != w.cacheBackupProvider || !w.cacheBackup.ValidFor(w.cacheBackupProvider) ||
		(w.queueTopic != "" && w.queueTopic != cacheBackupTaskTopic(w.cacheBackupProvider)) ||
		(!beforeWrite && !dispatched.Valid) || (beforeWrite && dispatched.Valid && storedStatus != "applying") {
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
		return s.dispatchSingleMutationReceipt(ctx, task, w, cacheBackupDispatch(w, apply), err, "cache_backup")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	if w.cacheBackupProvider == provider.AlibabaECS && len(w.cacheBackupReceipt.JobIDs) == 0 {
		return false, s.transition(ctx, task, w.Status, "needs_review", "cache_backup_receipt_missing", "")
	}
	status, evidence, err := creator.ObserveCacheBackup(ctx, scope, w.cacheBackup, w.cacheBackupDispatchedAt, w.cacheBackupReceipt)
	if err == nil && status == provider.ActionSucceeded {
		return false, s.confirmCacheBackup(ctx, task, w, evidence)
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

func (s Store) confirmCacheBackup(ctx context.Context, task mq.Task, w work, evidence provider.CacheBackupEvidence) error {
	if !validCacheBackupEvidence(w, evidence) {
		return s.transition(ctx, task, w.Status, "needs_review", "cache_backup_requires_evidence", "")
	}
	files, err := json.Marshal(append([]string{}, evidence.FileIDs...))
	if err != nil {
		return err
	}
	const reason = "cache_backup_observed"
	err = s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		current := w
		current.cacheBackupReceipt.JobIDs = nil
		if err := checkCacheBackup(ctx, tx, &current); err != nil {
			return err
		}
		if current.cacheBackupReceipt.Variant != w.cacheBackupReceipt.Variant || !slices.Equal(current.cacheBackupReceipt.JobIDs, w.cacheBackupReceipt.JobIDs) {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_cache_backup_intents SET backup_id=NULLIF($2,''),
			backup_file_ids=ARRAY(SELECT jsonb_array_elements_text($3::jsonb)) WHERE operation_id=$1`, w.ID, evidence.BackupID, string(files)); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}
