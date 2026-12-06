package operations

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

const CacheRecoveryMigration = "0275_tencent_cache_recovery"
const recoverCacheInstance = "recover-cache-instance"
const CacheRecoveryObserved = "cache_recovery_observed"
const cacheRecoveryTopic = "cmp.cache-recovery.tencent.v1"
const alibabaCacheRecoveryTopic = "cmp.cache-recovery.alibaba.v1"
const AlibabaCacheRecoveryMigration = "0276_alibaba_cache_recovery"
const HuaweiCacheRecoveryMigration = "0277_huawei_cache_recovery"
const AlibabaClassicCacheRecoveryMigration = "0278_alibaba_classic_cache_recovery"
const CacheRecoverySourcesMigration = "0279_cache_recovery_sources"
const HuaweiClusterCacheRecoveryMigration = "0280_huawei_cluster_cache_recovery"
const alibabaClassicCacheRecoveryTopic = "cmp.cache-recovery.alibaba-classic.v1"
const huaweiCacheRecoveryTopic = "cmp.cache-recovery.huawei.v1"
const huaweiClusterCacheRecoveryTopic = "cmp.cache-recovery.huawei-cluster.v1"

type CacheRecoveryInput struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	provider.CacheRecovery
}

type CacheRecoveryView struct {
	provider.CacheRecovery
	TargetID            string `json:"target_id,omitempty"`
	ClassicBackupSHA256 string `json:"classic_backup_sha256,omitempty"`
}

func MigrateCacheRecovery(ctx context.Context, db *sql.DB) error {
	if err := dbschema.Apply(ctx, db, CacheRecoveryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlibabaCacheRecoveryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, HuaweiCacheRecoveryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, AlibabaClassicCacheRecoveryMigration); err != nil {
		return err
	}
	if err := dbschema.Apply(ctx, db, CacheRecoverySourcesMigration); err != nil {
		return err
	}
	return dbschema.Apply(ctx, db, HuaweiClusterCacheRecoveryMigration)
}

func cacheRecoveryTopicFor(vendor string, classic bool, destinationMode string) string {
	switch vendor {
	case provider.TencentCVM:
		return cacheRecoveryTopic
	case provider.AlibabaECS:
		if classic {
			return alibabaClassicCacheRecoveryTopic
		}
		return alibabaCacheRecoveryTopic
	case provider.HuaweiECS:
		if destinationMode != "" {
			return huaweiClusterCacheRecoveryTopic
		}
		return huaweiCacheRecoveryTopic
	default:
		return ""
	}
}

func cacheRecoveryEnqueueTopic(ctx context.Context, tx *sql.Tx, op Operation) (string, error) {
	var vendor, mode string
	var classic bool
	err := tx.QueryRowContext(ctx, `SELECT a.provider,i.classic_backup_operation_id IS NOT NULL,COALESCE(i.spec->>'destination_mode','') FROM cmp_cloud_accounts AS a
		JOIN cmp_instance_operations AS o USING (tenant_id,account_id)
		JOIN cmp_cache_recovery_intents AS i USING(operation_id) WHERE o.operation_id=$1`, op.ID).Scan(&vendor, &classic, &mode)
	if err != nil {
		return "", err
	}
	if topic := cacheRecoveryTopicFor(vendor, classic, mode); topic != "" {
		return topic, nil
	}
	return "", ErrInvalid
}

func (s Store) SubmitCacheRecovery(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input CacheRecoveryInput) (Operation, error) {
	if !input.ValidFor(provider.TencentCVM) && !input.ValidFor(provider.AlibabaECS) && !input.ValidFor(provider.HuaweiECS) {
		return Operation{}, ErrInvalid
	}
	data, err := json.Marshal(struct {
		CacheRecoveryInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(recoverCacheInstance+"\x00"), data...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.CacheInstance, input.Account, input.Region,
		input.SourceID, recoverCacheInstance, "", digest, func(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			if !input.ValidFor(target.Provider) {
				return nil, ErrInvalid
			}
			if err := lockOwnedCreationAccount(ctx, tx, actor, input.Account); err != nil {
				return nil, err
			}
			revisions, err := inventory.CheckCacheRecoveryPlacement(ctx, tx, actor, input.Account, input.Region, target, input.CacheRecovery, true)
			if err != nil {
				return nil, err
			}
			var proof []byte
			if input.BackupOperationID != "" {
				_, digest, err := readClassicCacheRecoveryBatch(ctx, tx, actor, input.CacheRecovery, target, true, true)
				if err != nil {
					return nil, err
				}
				proof = digest[:]
			}
			if input.DestinationID != "" {
				if err := checkCacheRecoveryDestination(ctx, tx, actor, input.Account, input.Region, target, input.CacheRecovery, "", true); err != nil {
					return nil, err
				}
			}
			return func(id string) error {
				if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_cache_recovery_intents(operation_id,spec,marker,vpc_revision,subnet_revision,group_revision,
					destination_id,destination_scope_id,classic_backup_operation_id,classic_backup_digest)
					VALUES ($1,$2::jsonb,$3,$4,$5,$6,$7,CASE WHEN $7<>'' THEN $8::bigint END,NULLIF($9,''),$10)`,
					id, string(data), rand.Text(), revisions[0], revisions[1], revisions[2], input.DestinationID, target.ScopeID,
					input.BackupOperationID, proof); err != nil {
					return err
				}
				if input.DestinationID != "" {
					return reserveCacheRecoveryDestination(ctx, tx, id, target.ScopeID, input.DestinationID)
				}
				return nil
			}, nil
		})
}

func checkCacheRecovery(ctx context.Context, tx *sql.Tx, w *work) error {
	var scopeID int64
	var spec, classicDigest []byte
	var classicBackupID string
	var expected [3]int64
	var observer creationObserver
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,i.spec,i.marker,i.provider_resource_id,i.vpc_revision,i.subnet_revision,i.group_revision,
		i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision,
		COALESCE(i.classic_backup_operation_id,''),i.classic_backup_digest
		FROM cmp_cache_recovery_intents AS i JOIN cmp_instance_operations AS o USING(operation_id) WHERE operation_id=$1`, w.ID).Scan(
		&scopeID, &spec, &w.cacheRecoveryToken, &w.network.resourceID, &expected[0], &expected[1], &expected[2],
		&observer.principal, &observer.membership, &observer.credential, &classicBackupID, &classicDigest)
	if err != nil {
		return err
	}
	var recovery provider.CacheRecovery
	if err := json.Unmarshal(spec, &recovery); err != nil {
		return err
	}
	w.cacheRecovery = recovery
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.CacheInstance)
	if err != nil {
		return err
	}
	if classicBackupID != w.cacheRecovery.BackupOperationID ||
		(w.queueTopic != "" && w.queueTopic != cacheRecoveryTopicFor(target.Provider, classicBackupID != "", w.cacheRecovery.DestinationMode)) {
		return ErrConflict
	}
	if !w.cacheRecovery.ValidFor(target.Provider) || w.cacheRecovery.SourceID != w.AssetID || target.CredentialRevision != w.credential {
		return identity.ErrAccountStale
	}
	if err := lockOwnedCreationAccount(ctx, tx, w.actor, w.Account); err != nil {
		return err
	}
	actor := w.actor
	if !beforeWrite && observer.principal != "" {
		actor.Principal = observer.principal
	}
	if classicBackupID != "" {
		if err := loadClassicCacheRecoveryBatch(ctx, tx, w, actor, target, classicDigest, beforeWrite); err != nil {
			return err
		}
	}
	actual, err := inventory.CheckCacheRecoveryPlacement(ctx, tx, actor, w.Account, w.Region, target, w.cacheRecovery, beforeWrite)
	if err != nil {
		return err
	}
	if actual != expected {
		return identity.ErrAccountStale
	}
	if w.cacheRecovery.DestinationID != "" {
		return checkCacheRecoveryDestination(ctx, tx, actor, w.Account, w.Region, target, w.cacheRecovery, w.ID, beforeWrite)
	}
	return nil
}

func (s Store) processCacheRecovery(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	recoverer, ok := client.(provider.CacheRecoverer)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	scope.Kind = provider.CacheInstance
	spec := w.cacheRecovery
	if spec.BackupOperationID != "" {
		spec.ClassicBackup = &w.cacheRecoveryBatch
	}
	if w.Status == "queued" {
		send, err := recoverer.PrepareCacheRecovery(ctx, scope, spec, w.cacheRecoveryToken)
		if err != nil || send == nil || ctx.Err() != nil {
			return s.rejectCreationPreflight(ctx, task, w, err)
		}
		return s.dispatchPreparedResource(ctx, task, w, func(ctx context.Context, _ work) (provider.LaunchReceipt, error) { return send(ctx) })
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, w.Status, "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	receipt := provider.LaunchReceipt{RequestID: w.ProviderRequestID, ResourceID: w.network.resourceID}
	target, err := recoverer.ObserveCacheRecovery(ctx, scope, spec, w.cacheRecoveryToken, receipt)
	if err == nil && target.ID != "" {
		if !target.ValidCache() || target.ID == w.AssetID || (receipt.ResourceID != "" && receipt.ResourceID != target.ID) ||
			(w.cacheRecovery.DestinationID != "" && target.ID != w.cacheRecovery.DestinationID) {
			return false, s.transition(ctx, task, w.Status, "needs_review", "cache_recovery_requires_evidence", "")
		}
		return false, s.confirmCacheRecovery(ctx, task, w, target)
	}
	if task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) || provider.IsFailure(err, provider.Unauthorized) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "cache_recovery_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmCacheRecovery(ctx context.Context, task mq.Task, w work, object provider.Object) error {
	const reason = CacheRecoveryObserved
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		current := w
		if err := checkCacheRecovery(ctx, tx, &current); err != nil {
			return err
		}
		if current.cacheRecovery != w.cacheRecovery || current.cacheRecoveryToken != w.cacheRecoveryToken ||
			current.network.resourceID != w.network.resourceID || current.cacheRecoveryBatchDigest != w.cacheRecoveryBatchDigest {
			return ErrConflict
		}
		scopeID, err := inventory.LockCacheScope(ctx, tx, w.actor.Tenant, w.Account, w.Region)
		if err != nil {
			return err
		}
		var updated string
		err = tx.QueryRowContext(ctx, `UPDATE cmp_cache_recovery_intents SET provider_resource_id=$2,registered_scope_id=$3
			WHERE operation_id=$1 AND registered_scope_id IS NULL AND (provider_resource_id='' OR provider_resource_id=$2)
			  AND NOT EXISTS(SELECT FROM cmp_cache_recovery_intents WHERE (registered_scope_id,provider_resource_id)=($3,$2))
			RETURNING operation_id`, w.ID, object.ID, scopeID).Scan(&updated)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if w.cacheRecovery.DestinationID == "" {
			if _, err := inventory.RegisterCreatedAsset(ctx, tx, w.actor, w.Account, w.Region, provider.CacheInstance, w.credential, object); err != nil {
				return err
			}
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, ErrConflict) || errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) {
		return s.transition(ctx, task, w.Status, "needs_review", "cache_recovery_requires_evidence", "")
	}
	return err
}

func readCacheRecoveryIntent(ctx context.Context, tx *sql.Tx, id string) (*CacheRecoveryView, error) {
	var view CacheRecoveryView
	var data, digest []byte
	if err := tx.QueryRowContext(ctx, `SELECT spec,provider_resource_id,classic_backup_digest FROM cmp_cache_recovery_intents WHERE operation_id=$1`, id).
		Scan(&data, &view.TargetID, &digest); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &view.CacheRecovery); err != nil {
		return nil, err
	}
	view.ClassicBackupSHA256 = hex.EncodeToString(digest)
	return &view, nil
}
