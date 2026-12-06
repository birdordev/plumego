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

const DatabaseBackupCreationMigration = "0283_database_backup_creation"
const AlibabaDatabaseBackupMigration = "0284_alibaba_database_backup_creation"
const TencentDatabaseBackupMigration = "0285_tencent_database_backup_creation"
const RDSDatabaseBackupEnginesMigration = "0286_rds_database_backup_engines"
const createDatabaseBackup = "create-database-backup"
const DatabaseBackupObserved = "database_backup_observed"
const databaseBackupTopic = "cmp.database-backup.huawei.v1"
const alibabaDatabaseBackupTopic = "cmp.database-backup.alibaba.v1"
const tencentDatabaseBackupTopic = "cmp.database-backup.tencent.v1"
const rdsDatabaseBackupTopic = "cmp.database-backup.rds.v2"
const databaseBackupAttempts = 121
const longDatabaseBackupAttempts = 601

type DatabaseBackupInput struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	AssetID string `json:"asset_id"`
}

type DatabaseBackupView struct {
	DatabaseBackupEvidenceIntent
	Name             string `json:"name,omitempty"`
	BackupID         string `json:"backup_id,omitempty"`
	ProviderJobID    string `json:"provider_job_id,omitempty"`
	ProviderBackupID string `json:"provider_backup_id,omitempty"`
	BackupMethod     string `json:"backup_method,omitempty"`
}

func MigrateDatabaseBackupCreation(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DatabaseBackupCreationMigration)
}

func MigrateAlibabaDatabaseBackup(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, AlibabaDatabaseBackupMigration)
}

func MigrateTencentDatabaseBackup(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentDatabaseBackupMigration)
}

func MigrateRDSDatabaseBackupEngines(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, RDSDatabaseBackupEnginesMigration)
}

func databaseBackupTaskTopic(vendor, engine string) string {
	switch vendor {
	case provider.HuaweiECS:
		if engine == "sqlserver" {
			return rdsDatabaseBackupTopic
		}
		return databaseBackupTopic
	case provider.AlibabaECS:
		if engine == "sqlserver" || engine == "mariadb" {
			return rdsDatabaseBackupTopic
		}
		return alibabaDatabaseBackupTopic
	case provider.TencentCVM:
		return tencentDatabaseBackupTopic
	default:
		return ""
	}
}

func (s Store) SubmitDatabaseBackup(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input DatabaseBackupInput) (Operation, error) {
	if !provider.ValidDatabaseBackupSource(input.AssetID) {
		return Operation{}, ErrInvalid
	}
	data, err := json.Marshal(struct {
		DatabaseBackupInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, err
	}
	digest := sha256.Sum256(append([]byte(createDatabaseBackup+"\x00"), data...))
	return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.DatabaseInstance,
		input.Account, input.Region, input.AssetID, createDatabaseBackup, "", digest,
		func(ctx context.Context, tx *sql.Tx, _ identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
			details, err := inventory.DatabaseBackupMutationTarget(ctx, tx, target, input.AssetID)
			if err != nil {
				return nil, err
			}
			if !provider.SupportsDatabaseBackupCreation(target.Provider, input.AssetID, details) {
				return nil, ErrInvalid
			}
			return func(id string) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_database_backup_intents(operation_id,engine,marker,provider,scope_id)
					VALUES ($1,$2,$3,$4,$5)`, id, details.Engine, "cmp-rds-"+rand.Text(), target.Provider, target.ScopeID)
				return err
			}, nil
		})
}

func checkDatabaseBackup(ctx context.Context, tx *sql.Tx, w *work) error {
	var scopeID int64
	var storedProvider string
	var observer creationObserver
	var dispatched sql.NullTime
	intent := &w.databaseBackup
	intent.ID = w.AssetID
	receipt := &w.databaseBackupReceipt
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,i.provider,i.engine,i.marker,COALESCE(o.provider_request_id,''),i.provider_job_id,i.provider_backup_id,i.backup_method,i.observation_reviewer,
		i.observation_membership_revision,i.observation_credential_revision,
		(SELECT recorded_at FROM cmp_instance_operation_events WHERE (operation_id,status)=(o.operation_id,'applying')
		    ORDER BY event_id LIMIT 1)
		FROM cmp_database_backup_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1 AND (i.scope_id IS NULL OR i.scope_id=o.scope_id)`, w.ID).Scan(&scopeID, &storedProvider, &intent.Engine, &intent.Marker, &receipt.RequestID,
		&receipt.JobID, &receipt.BackupID, &receipt.Method, &observer.principal, &observer.membership, &observer.credential, &dispatched)
	if err != nil {
		return err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	if storedProvider != target.Provider || !intent.ValidFor(target.Provider) || (!beforeWrite && !dispatched.Valid) ||
		(w.queueTopic != "" && w.queueTopic != databaseBackupTaskTopic(target.Provider, intent.Engine)) {
		return ErrConflict
	}
	details, err := inventory.DatabaseBackupMutationTarget(ctx, tx, target, w.AssetID)
	if err != nil {
		return err
	}
	if !provider.SupportsDatabaseBackupCreation(target.Provider, w.AssetID, details) || details.Engine != intent.Engine {
		return identity.ErrAccountStale
	}
	w.databaseBackupDispatchAt = dispatched.Time
	return nil
}

func (s Store) processDatabaseBackup(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	scope.Kind = provider.DatabaseInstance
	creator, ok := client.(provider.DatabaseBackupCreator)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	if w.Status == "queued" {
		apply, err := creator.PrepareDatabaseBackup(ctx, scope, w.databaseBackup)
		return s.dispatchSingleMutationReceipt(ctx, task, w, databaseBackupDispatch(w.ID, scope.Provider, w.databaseBackup.Engine, apply), err, "database_backup")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	receipt := w.databaseBackupReceipt
	if !receipt.ValidFor(scope.Provider, w.databaseBackup.Engine) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "database_backup_receipt_missing", "")
	}
	result, evidence, err := creator.ObserveDatabaseBackup(ctx, scope, w.databaseBackup, w.databaseBackupDispatchAt, receipt)
	if err == nil && result == provider.ActionSucceeded && receipt.Matches(scope.Provider, w.databaseBackup.Engine, evidence) {
		return false, s.confirmDatabaseBackup(ctx, task, w, evidence)
	}
	if err == nil && result == provider.ActionFailed {
		return false, s.transition(ctx, task, w.Status, "failed", "database_backup_failed", "")
	}
	if task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) ||
		provider.IsFailure(err, provider.Unauthorized) || provider.IsFailure(err, provider.Unsupported) ||
		(err == nil && result != provider.ActionPending) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "database_backup_requires_evidence", "")
	}
	return true, nil
}

func databaseBackupDispatch(id, vendor, engine string, apply func(context.Context) (provider.DatabaseBackupReceipt, error)) func(context.Context) (singleMutationReceipt, error) {
	if apply == nil {
		return nil
	}
	return func(ctx context.Context) (singleMutationReceipt, error) {
		receipt, err := apply(ctx)
		if err != nil {
			return singleMutationReceipt{}, err
		}
		if !requestIDPattern.MatchString(receipt.RequestID) || !receipt.ValidFor(vendor, engine) {
			return singleMutationReceipt{}, &provider.Failure{Kind: provider.OutcomeUnknown}
		}
		result := singleMutationReceipt{requestID: receipt.RequestID}
		if receipt.Method != "" {
			result.persist = func(ctx context.Context, tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE cmp_database_backup_intents SET provider_job_id=$2,provider_backup_id=$3,backup_method=$4
					WHERE operation_id=$1`, id, receipt.JobID, receipt.BackupID, receipt.Method)
				return err
			}
		}
		return result, nil
	}
}

func (s Store) confirmDatabaseBackup(ctx context.Context, task mq.Task, w work, backup string) error {
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: DatabaseBackupObserved}, func(ctx context.Context, tx *sql.Tx) error {
		current := w
		if err := checkDatabaseBackup(ctx, tx, &current); err != nil {
			return err
		}
		if current.databaseBackup != w.databaseBackup || current.databaseBackupReceipt != w.databaseBackupReceipt ||
			!current.databaseBackupDispatchAt.Equal(w.databaseBackupDispatchAt) {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_database_backup_intents SET backup_id=$2 WHERE operation_id=$1`, w.ID, backup); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", DatabaseBackupObserved, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}

func readDatabaseBackupIntent(ctx context.Context, tx *sql.Tx, id string) (*DatabaseBackupView, error) {
	var intent DatabaseBackupView
	err := tx.QueryRowContext(ctx, `SELECT engine,CASE WHEN backup_id IS NOT NULL AND (provider='huawei-ecs' OR
		(provider='tencent-cvm' AND engine IN ('mysql','sqlserver'))) THEN marker ELSE '' END,
		COALESCE(backup_id,''),provider_job_id,provider_backup_id,backup_method
		FROM cmp_database_backup_intents WHERE operation_id=$1`,
		id).Scan(&intent.Engine, &intent.Name, &intent.BackupID, &intent.ProviderJobID, &intent.ProviderBackupID, &intent.BackupMethod)
	return &intent, err
}

func approveDatabaseBackupObservation(ctx context.Context, tx *sql.Tx, op Operation, access identity.AccountAccess, credential int64) error {
	dispatched, err := instanceDispatchRecorded(ctx, tx, op.ID)
	if err != nil {
		return err
	}
	if !dispatched || access.CredentialRevision != credential {
		return ErrConflict
	}
	var storedProvider, engine string
	receipt := provider.DatabaseBackupReceipt{RequestID: op.ProviderRequestID}
	if err := tx.QueryRowContext(ctx, `SELECT provider,engine,provider_job_id,provider_backup_id,backup_method FROM cmp_database_backup_intents
		WHERE operation_id=$1 FOR UPDATE`, op.ID).Scan(&storedProvider, &engine, &receipt.JobID, &receipt.BackupID, &receipt.Method); err != nil {
		return err
	}
	if storedProvider != access.Provider || databaseBackupTaskTopic(storedProvider, engine) == "" || !receipt.ValidFor(access.Provider, engine) {
		return ErrConflict
	}
	return nil
}
