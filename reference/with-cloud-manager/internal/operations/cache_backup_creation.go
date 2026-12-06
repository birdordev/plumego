package operations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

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
const CacheBackupObserved = "cache_backup_observed"
const cacheBackupTopic = "cmp.cache-backup.v1"
const tencentCacheBackupTopic = "cmp.cache-backup.tencent.v1"
const alibabaCacheBackupTopic = "cmp.cache-backup.alibaba.v1"

type CacheBackupInput struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	AssetID string `json:"asset_id"`
}

type CacheBackupView struct {
	BackupID        string   `json:"backup_id,omitempty"`
	BackupFileIDs   []string `json:"backup_file_ids,omitempty"`
	ProviderJobIDs  []string `json:"provider_job_ids,omitempty"`
	ProviderVariant string   `json:"provider_variant,omitempty"`
	CacheBackupEvidenceIntent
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
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,o.status,COALESCE(o.provider_request_id,''),i.marker,i.provider,i.observation_reviewer,i.observation_membership_revision,
		i.observation_credential_revision,to_jsonb(i.provider_job_ids),i.provider_variant,
		(SELECT recorded_at FROM cmp_instance_operation_events WHERE (operation_id,status)=(o.operation_id,'applying')
			ORDER BY event_id LIMIT 1)
		FROM cmp_cache_backup_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1`, w.ID).Scan(&scopeID, &storedStatus, &w.cacheBackupReceipt.RequestID, &w.cacheBackup.Marker, &w.cacheBackupProvider, &observer.principal, &observer.membership,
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
	w.cacheBackupCredential = target.CredentialRevision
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
	var checkpointErr error
	var advanced bool
	var progress provider.CacheBackupProgress
	if w.cacheBackupProvider == provider.AlibabaECS {
		checkpoints, err := s.readCacheBackupCheckpoints(ctx, w)
		if err != nil {
			return false, err
		}
		progress.Jobs = checkpoints
		progress.SaveJob = func(ctx context.Context, job string, evidence provider.CacheBackupJobCheckpoint) error {
			var added bool
			added, checkpointErr = s.saveCacheBackupCheckpoint(ctx, task, w, job, evidence)
			advanced = advanced || added
			return checkpointErr
		}
	}
	status, evidence, err := creator.ObserveCacheBackup(ctx, scope, w.cacheBackup, w.cacheBackupDispatchedAt, w.cacheBackupReceipt, progress)
	if checkpointErr != nil {
		if errors.Is(checkpointErr, identity.ErrForbidden) || errors.Is(checkpointErr, identity.ErrAccountStale) || errors.Is(checkpointErr, ErrConflict) {
			return false, s.endUnavailable(ctx, task, w)
		}
		return false, checkpointErr
	}
	if err == nil && status == provider.ActionSucceeded {
		err := s.confirmCacheBackup(ctx, task, w, evidence)
		if errors.Is(err, errCacheBackupEvidenceStale) {
			return true, nil
		}
		return false, err
	}
	if err == nil && status == provider.ActionFailed {
		return false, s.transition(ctx, task, w.Status, "failed", "cache_backup_failed", "")
	}
	if provider.IsFailure(err, provider.InvalidResponse) ||
		provider.IsFailure(err, provider.Unauthorized) || provider.IsFailure(err, provider.PreconditionFailed) || provider.IsFailure(err, provider.Unsupported) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "cache_backup_requires_evidence", "")
	}
	if advanced {
		// 只有首次核实的任务才延续本轮。刷新已有检查点仍使用普通重试预算。
		return true, &operationReadDeferred{retryAt: time.Now().Add(15 * time.Second)}
	}
	if task.Attempts >= task.MaxAttempts {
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
	err = s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: CacheBackupObserved}, func(ctx context.Context, tx *sql.Tx) error {
		current := w
		current.cacheBackupReceipt.JobIDs = nil
		if err := checkCacheBackup(ctx, tx, &current); err != nil {
			return err
		}
		if !sameCacheBackupReceipt(current, w) {
			return ErrConflict
		}
		var validUntil sql.NullTime
		if !evidence.ValidUntil.IsZero() {
			validUntil = sql.NullTime{Time: evidence.ValidUntil, Valid: true}
		}
		result, err := tx.ExecContext(ctx, `UPDATE cmp_cache_backup_intents SET backup_id=NULLIF($2,''),
			backup_file_ids=ARRAY(SELECT jsonb_array_elements_text($3::jsonb)), backup_evidence_valid_until=$4
			WHERE operation_id=$1 AND ($4::timestamptz IS NULL OR clock_timestamp()<$4)`, w.ID, evidence.BackupID, string(files), validUntil)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count != 1 {
			return errCacheBackupEvidenceStale
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", CacheBackupObserved, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}

func sameCacheBackupReceipt(current, prior work) bool {
	return current.cacheBackupCredential == prior.cacheBackupCredential && current.cacheBackupReceipt.RequestID == prior.cacheBackupReceipt.RequestID &&
		current.cacheBackupReceipt.Variant == prior.cacheBackupReceipt.Variant && slices.Equal(current.cacheBackupReceipt.JobIDs, prior.cacheBackupReceipt.JobIDs)
}
