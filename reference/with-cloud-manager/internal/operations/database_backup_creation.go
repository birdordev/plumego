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
const createDatabaseBackup = "create-database-backup"
const databaseBackupTopic = "cmp.database-backup.huawei.v1"
const databaseBackupAttempts = 121

type DatabaseBackupInput struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	AssetID string `json:"asset_id"`
}

type DatabaseBackupView struct {
	Engine   string `json:"engine"`
	Name     string `json:"name,omitempty"`
	BackupID string `json:"backup_id,omitempty"`
}

func MigrateDatabaseBackupCreation(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DatabaseBackupCreationMigration)
}

func (s Store) SubmitDatabaseBackup(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input DatabaseBackupInput) (Operation, error) {
	if !provider.ValidDatabaseRecoveryInstanceID(provider.HuaweiECS, input.AssetID) {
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
				_, err := tx.ExecContext(ctx, `INSERT INTO cmp_database_backup_intents(operation_id,engine,marker)
					VALUES ($1,$2,$3)`, id, details.Engine, "cmp-rds-"+rand.Text())
				return err
			}, nil
		})
}

func checkDatabaseBackup(ctx context.Context, tx *sql.Tx, w *work) error {
	var scopeID int64
	var observer creationObserver
	var dispatched sql.NullTime
	intent := &w.databaseBackup
	intent.ID = w.AssetID
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,i.engine,i.marker,COALESCE(o.provider_request_id,''),i.observation_reviewer,
		i.observation_membership_revision,i.observation_credential_revision,
		(SELECT recorded_at FROM cmp_instance_operation_events WHERE (operation_id,status)=(o.operation_id,'applying')
		    ORDER BY event_id LIMIT 1)
		FROM cmp_database_backup_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1`, w.ID).Scan(&scopeID, &intent.Engine, &intent.Marker, &w.ProviderRequestID, &observer.principal, &observer.membership, &observer.credential, &dispatched)
	if err != nil {
		return err
	}
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	if !intent.ValidFor(target.Provider) || (!beforeWrite && !dispatched.Valid) ||
		(w.queueTopic != "" && w.queueTopic != databaseBackupTopic) {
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
		return s.dispatchSingleMutation(ctx, task, w, apply, err, "database_backup")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, "applying", "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	result, evidence, err := creator.ObserveDatabaseBackup(ctx, scope, w.databaseBackup, w.databaseBackupDispatchAt, w.ProviderRequestID)
	if err == nil && result == provider.ActionSucceeded && provider.ValidManualDatabaseBackupID(scope.Provider, evidence) &&
		(w.ProviderRequestID == "" || evidence == w.ProviderRequestID) {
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

func (s Store) confirmDatabaseBackup(ctx context.Context, task mq.Task, w work, backup string) error {
	const reason = "database_backup_observed"
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		current := w
		if err := checkDatabaseBackup(ctx, tx, &current); err != nil {
			return err
		}
		if current.databaseBackup != w.databaseBackup || current.ProviderRequestID != w.ProviderRequestID ||
			!current.databaseBackupDispatchAt.Equal(w.databaseBackupDispatchAt) {
			return ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cmp_database_backup_intents SET backup_id=$2 WHERE operation_id=$1`, w.ID, backup); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) || errors.Is(err, ErrConflict) {
		return s.endUnavailable(ctx, task, w)
	}
	return err
}

func readDatabaseBackupIntent(ctx context.Context, tx *sql.Tx, id string) (*DatabaseBackupView, error) {
	var intent DatabaseBackupView
	err := tx.QueryRowContext(ctx, `SELECT engine,CASE WHEN backup_id IS NOT NULL THEN marker ELSE '' END,COALESCE(backup_id,'')
		FROM cmp_database_backup_intents WHERE operation_id=$1`,
		id).Scan(&intent.Engine, &intent.Name, &intent.BackupID)
	return &intent, err
}

func approveDatabaseBackupObservation(ctx context.Context, tx *sql.Tx, op Operation, access identity.AccountAccess, credential int64) error {
	dispatched, err := instanceDispatchRecorded(ctx, tx, op.ID)
	if err != nil {
		return err
	}
	if !dispatched || access.Provider != provider.HuaweiECS || access.CredentialRevision != credential ||
		(op.ProviderRequestID != "" && !provider.ValidManualDatabaseBackupID(access.Provider, op.ProviderRequestID)) {
		return ErrConflict
	}
	return nil
}
