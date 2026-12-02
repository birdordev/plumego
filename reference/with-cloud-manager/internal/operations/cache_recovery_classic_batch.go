package operations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func readClassicCacheRecoveryBatch(ctx context.Context, tx *sql.Tx, actor identity.Scope, spec provider.CacheRecovery,
	target inventory.MutationTarget) (provider.ClassicCacheRecoveryBatch, [32]byte, error) {
	var batch provider.ClassicCacheRecoveryBatch
	var jobs, files []byte
	err := tx.QueryRowContext(ctx, `SELECT first.recorded_at,o.updated_at,to_jsonb(b.provider_job_ids),to_jsonb(b.backup_file_ids)
		FROM cmp_cache_backup_intents b JOIN cmp_instance_operations o USING(operation_id)
		JOIN LATERAL (SELECT recorded_at FROM cmp_instance_operation_events
			WHERE (operation_id,status)=(o.operation_id,'applying') ORDER BY event_id LIMIT 1) first ON true
		WHERE (o.operation_id,o.tenant_id,o.project_id,o.scope_id,o.external_id)=($1,$2,$3,$4,$5)
		  AND (o.action,o.status,o.outcome_reason)=('create-cache-backup','succeeded','cache_backup_observed')
		  AND (o.credential_revision,o.ownership_revision)=($6,$7)
		  AND b.provider='alibaba-ecs' AND b.provider_variant=$8 AND b.backup_id IS NULL
		  AND cardinality(b.backup_file_ids) BETWEEN 2 AND $9
		  AND cardinality(b.provider_job_ids) BETWEEN 1 AND $9
		FOR SHARE OF o,b`, spec.BackupOperationID, actor.Tenant, actor.Project, target.ScopeID, spec.SourceID,
		target.CredentialRevision, target.OwnershipRevision, provider.AlibabaClassicCacheCluster, provider.MaxAlibabaCacheBackupJobs).
		Scan(&batch.DispatchedAt, &batch.CompletedAt, &jobs, &files)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrConflict
	}
	if err != nil {
		return batch, [32]byte{}, err
	}
	if err := json.Unmarshal(jobs, &batch.Jobs); err != nil {
		return batch, [32]byte{}, err
	}
	if err := json.Unmarshal(files, &batch.Files); err != nil {
		return batch, [32]byte{}, err
	}
	batch.DispatchedAt = batch.DispatchedAt.UTC()
	batch.CompletedAt = batch.CompletedAt.UTC()
	if !batch.Valid() {
		return batch, [32]byte{}, ErrConflict
	}
	data, err := json.Marshal(batch)
	if err != nil {
		return batch, [32]byte{}, err
	}
	return batch, sha256.Sum256(data), nil
}

func loadClassicCacheRecoveryBatch(ctx context.Context, tx *sql.Tx, w *work, actor identity.Scope, target inventory.MutationTarget, expected []byte) error {
	batch, digest, err := readClassicCacheRecoveryBatch(ctx, tx, actor, w.cacheRecovery, target)
	if err != nil {
		return err
	}
	if !bytes.Equal(digest[:], expected) {
		return ErrConflict
	}
	w.cacheRecoveryBatch, w.cacheRecoveryBatchDigest = batch, digest
	return nil
}
