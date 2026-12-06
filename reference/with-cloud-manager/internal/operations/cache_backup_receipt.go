package operations

import (
	"context"
	"database/sql"
	"encoding/json"

	"with-cloud-manager/internal/provider"
)

func cacheBackupDispatch(w work, apply func(context.Context) (provider.CacheBackupReceipt, error)) func(context.Context) (singleMutationReceipt, error) {
	if apply == nil {
		return nil
	}
	return func(ctx context.Context) (singleMutationReceipt, error) {
		providerReceipt, err := apply(ctx)
		result := singleMutationReceipt{requestID: providerReceipt.RequestID}
		if err != nil || w.cacheBackupProvider != provider.AlibabaECS {
			return result, err
		}
		if !provider.ValidAlibabaCacheBackupJobs(providerReceipt.JobIDs) || providerReceipt.Variant == "" {
			return result, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		jobs, err := json.Marshal(providerReceipt.JobIDs)
		if err != nil {
			return result, err
		}
		result.persist = func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE cmp_cache_backup_intents SET provider_variant=$2,
				provider_job_ids=ARRAY(SELECT jsonb_array_elements_text($3::jsonb)) WHERE operation_id=$1`, w.ID, providerReceipt.Variant, string(jobs))
			return err
		}
		return result, nil
	}
}

func validCacheBackupEvidence(w work, evidence provider.CacheBackupEvidence) bool {
	if w.cacheBackupProvider == provider.AlibabaECS {
		return !evidence.ValidUntil.IsZero() && provider.ValidAlibabaCacheBackupJobs(w.cacheBackupReceipt.JobIDs) && provider.ValidAlibabaCacheBackupFiles(evidence.FileIDs) &&
			(evidence.BackupID == "" || provider.ValidCacheBackupID(provider.AlibabaECS, evidence.BackupID))
	}
	return len(evidence.FileIDs) == 0 && provider.ValidCacheBackupID(w.cacheBackupProvider, evidence.BackupID) &&
		(w.cacheBackupProvider != provider.HuaweiECS || w.ProviderRequestID == "" || w.ProviderRequestID == evidence.BackupID)
}

func readCacheBackupIntent(ctx context.Context, tx *sql.Tx, id string) (*CacheBackupView, error) {
	var intent CacheBackupView
	var jobs, files []byte
	var vendor string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(i.backup_id,''),to_jsonb(i.provider_job_ids),to_jsonb(i.backup_file_ids),i.provider_variant,i.provider,o.ownership_revision,o.credential_revision
		FROM cmp_cache_backup_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1`, id).Scan(&intent.BackupID, &jobs, &files, &intent.ProviderVariant, &vendor, &intent.OwnershipRevision, &intent.CredentialRevision)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(jobs, &intent.ProviderJobIDs); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(files, &intent.BackupFileIDs); err != nil {
		return nil, err
	}
	intent.Product = provider.CacheBackupProduct(vendor)
	return &intent, nil
}
