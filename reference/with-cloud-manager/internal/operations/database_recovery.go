package operations

import (
	"context"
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
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

const DatabaseRecoveryMigration = "0169_database_recovery"
const DatabaseRecoveryBackupsMigration = "0287_database_recovery_backups"
const HuaweiDatabaseRecoveryEnginesMigration = "0288_huawei_database_recovery_engines"
const TencentPostgresRecoveryMigration = "0289_tencent_postgres_recovery"
const AlibabaPostgresRecoveryMigration = "0290_alibaba_postgres_recovery"
const AlibabaSQLServerRecoveryMigration = "0291_alibaba_sqlserver_recovery"
const TencentSQLServerRecoveryMigration = "0292_tencent_sqlserver_recovery"
const TencentSQLServerPointRecoveryMigration = "0293_tencent_sqlserver_point_recovery"
const TencentSQLServerSelectedRecoveryMigration = "0294_tencent_sqlserver_selected_recovery"
const TencentSQLServerFileRecoveryMigration = "0295_tencent_sqlserver_file_recovery"
const TencentSQLServerRegionalRecoveryMigration = "0296_tencent_sqlserver_regional_recovery"
const TencentSQLServerRegionalPointRecoveryMigration = "0297_tencent_sqlserver_regional_point_recovery"
const TencentSQLServerRegionalFileRecoveryMigration = "0298_tencent_sqlserver_regional_file_recovery"
const recoverDatabaseInstance = "recover-database-instance"
const DatabaseRecoveryObserved = "database_recovery_observed"
const databaseRecoveryBackupTopic = "cmp.database-recovery.backup.v1"
const huaweiDatabaseRecoveryTopic = "cmp.database-recovery.huawei.v1"
const tencentPostgresRecoveryTopic = "cmp.database-recovery.tencent-postgresql.v1"
const alibabaPostgresRecoveryTopic = "cmp.database-recovery.alibaba-postgresql.v1"
const alibabaSQLServerRecoveryTopic = "cmp.database-recovery.alibaba-sqlserver.v1"
const tencentSQLServerRecoveryTopic = "cmp.database-recovery.tencent-sqlserver.v1"
const tencentSQLServerPointRecoveryTopic = "cmp.database-recovery.tencent-sqlserver-point.v1"
const tencentSQLServerSelectedRecoveryTopic = "cmp.database-recovery.tencent-sqlserver-selected.v1"
const tencentSQLServerFileRecoveryTopic = "cmp.database-recovery.tencent-sqlserver-file.v1"
const tencentSQLServerRegionalRecoveryTopic = "cmp.database-recovery.tencent-sqlserver-regional.v1"
const tencentSQLServerRegionalPointRecoveryTopic = "cmp.database-recovery.tencent-sqlserver-regional-point.v1"
const tencentSQLServerRegionalFileRecoveryTopic = "cmp.database-recovery.tencent-sqlserver-regional-file.v1"
const extendedDatabaseRecoveryAttempts = 1921

func databaseRecoveryTopic(sourceID string, recovery provider.DatabaseRecovery) string {
	engine, fromBackup := recovery.RecoveryEngine(), recovery.BackupID != ""
	if engine == "sqlserver" && provider.ValidDatabaseRecoveryInstanceID(provider.TencentCVM, engine, sourceID) {
		if recovery.DestinationRegion != "" {
			if recovery.BackupFileID != "" {
				return tencentSQLServerRegionalFileRecoveryTopic
			}
			if !fromBackup {
				return tencentSQLServerRegionalPointRecoveryTopic
			}
			return tencentSQLServerRegionalRecoveryTopic
		}
		if recovery.BackupFileID != "" {
			return tencentSQLServerFileRecoveryTopic
		}
		if len(recovery.DatabaseNames) != 0 {
			return tencentSQLServerSelectedRecoveryTopic
		}
		if !fromBackup {
			return tencentSQLServerPointRecoveryTopic
		}
		return tencentSQLServerRecoveryTopic
	}
	if engine == "sqlserver" && provider.ValidDatabaseRecoveryInstanceID(provider.AlibabaECS, engine, sourceID) {
		return alibabaSQLServerRecoveryTopic
	}
	if engine == "postgresql" && provider.ValidDatabaseRecoveryInstanceID(provider.AlibabaECS, engine, sourceID) {
		return alibabaPostgresRecoveryTopic
	}
	if engine == "postgresql" && provider.ValidDatabaseRecoveryInstanceID(provider.TencentCVM, engine, sourceID) {
		return tencentPostgresRecoveryTopic
	}
	if engine == "postgresql" || engine == "sqlserver" {
		return huaweiDatabaseRecoveryTopic
	}
	if fromBackup {
		return databaseRecoveryBackupTopic
	}
	return topic
}

func MigrateDatabaseRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DatabaseRecoveryMigration)
}

func MigrateDatabaseRecoveryBackups(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, DatabaseRecoveryBackupsMigration)
}

func MigrateHuaweiDatabaseRecoveryEngines(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, HuaweiDatabaseRecoveryEnginesMigration)
}

func MigrateTencentPostgresRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentPostgresRecoveryMigration)
}

func MigrateAlibabaPostgresRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, AlibabaPostgresRecoveryMigration)
}

func MigrateAlibabaSQLServerRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, AlibabaSQLServerRecoveryMigration)
}

func MigrateTencentSQLServerRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerRecoveryMigration)
}

func MigrateTencentSQLServerPointRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerPointRecoveryMigration)
}

func MigrateTencentSQLServerSelectedRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerSelectedRecoveryMigration)
}

func MigrateTencentSQLServerFileRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerFileRecoveryMigration)
}

func MigrateTencentSQLServerRegionalRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerRegionalRecoveryMigration)
}

func MigrateTencentSQLServerRegionalPointRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerRegionalPointRecoveryMigration)
}

func MigrateTencentSQLServerRegionalFileRecovery(ctx context.Context, db *sql.DB) error {
	return dbschema.Apply(ctx, db, TencentSQLServerRegionalFileRecoveryMigration)
}

type DatabaseRecoveryInput struct {
	Account    string    `json:"account"`
	Region     string    `json:"region"`
	ObservedAt time.Time `json:"observed_at"`
	provider.DatabaseRecovery
}

type DatabaseRecoveryView struct {
	provider.DatabaseRecovery
	ObservedAt          time.Time `json:"observed_at"`
	TargetID            string    `json:"target_id,omitempty"`
	CanRetryObservation bool      `json:"can_retry_observation,omitempty"`
}

func (s Store) SubmitDatabaseRecovery(ctx context.Context, token string, scope identity.Scope, key string, revision int64, input DatabaseRecoveryInput) (Operation, error) {
	input.ObservedAt, input.RestoreTime = input.ObservedAt.UTC(), input.RestoreTime.UTC()
	if input.ObservedAt.IsZero() || (input.DestinationRegion != "" && input.DestinationRegion == input.Region) ||
		(!input.ValidFor(provider.HuaweiECS) && !input.ValidFor(provider.AlibabaECS) && !input.ValidFor(provider.TencentCVM)) {
		return Operation{}, ErrInvalid
	}
	if len(input.DatabaseNames) != 0 {
		input.DatabaseNames = slices.Sorted(slices.Values(input.DatabaseNames))
	}
	data, err := json.Marshal(struct {
		DatabaseRecoveryInput
		Revision int64
	}{input, revision})
	if err != nil {
		return Operation{}, ErrInvalid
	}
	digest := sha256.Sum256(append([]byte(recoverDatabaseInstance+"\x00"), data...))
	submit := func(ctx context.Context) (Operation, error) {
		return s.submitApprovedAssetChange(ctx, token, scope, key, revision, provider.DatabaseInstance,
			input.Account, input.Region, input.SourceID, recoverDatabaseInstance, "", digest,
			func(ctx context.Context, tx *sql.Tx, actor identity.Scope, target inventory.MutationTarget) (func(string) error, error) {
				if !input.ValidFor(target.Provider) {
					return nil, ErrInvalid
				}
				if err := lockOwnedCreationAccount(ctx, tx, actor, input.Account); err != nil {
					return nil, err
				}
				if active, err := inventory.DatabaseMutationActive(ctx, tx, target.ScopeID, input.SourceID); err != nil {
					return nil, err
				} else if active {
					return nil, ErrConflict
				}
				if err := checkDatabaseRecoverySource(ctx, tx, target, input.DatabaseRecovery, input.ObservedAt); err != nil {
					return nil, err
				}
				var revisions [3]int64
				var destinationScope int64
				var err error
				if input.DestinationID == "" {
					revisions, err = inventory.CheckDatabaseRecoveryPlacement(ctx, tx, actor, input.Account, input.Region, target, input.DatabaseRecovery, true)
				} else {
					destinationScope, err = checkExistingDatabaseRecoveryDestination(ctx, tx, actor, input.Account, input.Region, target, input.DatabaseRecovery, true)
				}
				if err != nil {
					return nil, err
				}
				spec, err := json.Marshal(input.DatabaseRecovery)
				if err != nil {
					return nil, err
				}
				dependencies, err := json.Marshal(revisions)
				if err != nil {
					return nil, err
				}
				return func(id string) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO cmp_database_recovery_intents(operation_id,observed_at,spec,dependency_revisions)
					VALUES ($1,$2,$3::jsonb,$4::jsonb)`, id, input.ObservedAt, string(spec), string(dependencies))
					if err == nil && input.DestinationID != "" {
						return reserveDatabaseRecoveryDestination(ctx, tx, destinationScope, id, input.DestinationID)
					}
					return err
				}, nil
			})
	}
	if input.DestinationRegion == "" {
		return submit(ctx)
	}
	var op Operation
	err = pgretry.Retry(ctx, func(ctx context.Context) error {
		var err error
		op, err = submit(ctx)
		return err
	})
	return op, err
}

func checkDatabaseRecoverySource(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, spec provider.DatabaseRecovery, observedAt time.Time) error {
	if spec.BackupID != "" {
		return inventory.CheckDatabaseRecoveryBackup(ctx, tx, target, spec, observedAt)
	}
	return inventory.CheckDatabaseRecoveryPoint(ctx, tx, target, spec, observedAt)
}

func checkDatabaseRecovery(ctx context.Context, tx *sql.Tx, w *work) error {
	var scopeID int64
	var spec, encodedRevisions []byte
	var observer creationObserver
	err := tx.QueryRowContext(ctx, `SELECT o.scope_id,i.spec,i.dependency_revisions,i.provider_resource_id,
		i.observation_reviewer,i.observation_membership_revision,i.observation_credential_revision
		FROM cmp_database_recovery_intents AS i JOIN cmp_instance_operations AS o USING(operation_id)
		WHERE operation_id=$1`, w.ID).Scan(&scopeID, &spec, &encodedRevisions, &w.network.resourceID,
		&observer.principal, &observer.membership, &observer.credential)
	if err != nil {
		return err
	}
	var recovery provider.DatabaseRecovery
	if err := json.Unmarshal(spec, &recovery); err != nil {
		return err
	}
	w.databaseRecovery = recovery
	target, beforeWrite, err := resolveApprovedAssetChange(ctx, tx, w, scopeID, observer, provider.DatabaseInstance)
	if err != nil {
		return err
	}
	expectedTopic := databaseRecoveryTopic(w.AssetID, recovery)
	if !recovery.ValidFor(target.Provider) || recovery.SourceID != w.AssetID ||
		(w.queueTopic != "" && w.queueTopic != expectedTopic) ||
		(!beforeWrite && target.CredentialRevision != w.credential) {
		return identity.ErrAccountStale
	}
	if err := lockOwnedCreationAccount(ctx, tx, w.actor, w.Account); err != nil {
		return err
	}
	actor := w.actor
	if !beforeWrite && observer.principal != "" {
		actor.Principal = observer.principal
	}
	if w.databaseRecovery.DestinationID != "" {
		destinationScope, err := checkExistingDatabaseRecoveryDestination(ctx, tx, actor, w.Account, w.Region, target, w.databaseRecovery, beforeWrite)
		if err != nil {
			return err
		}
		if err := checkDatabaseRecoveryDestinationReservation(ctx, tx, destinationScope, w.ID, w.databaseRecovery.DestinationID); err != nil {
			return err
		}
		if beforeWrite {
			return checkDatabaseRecoverySource(ctx, tx, target, w.databaseRecovery, time.Time{})
		}
		return nil
	}
	if beforeWrite && w.databaseRecovery.BackupID != "" {
		if err := inventory.CheckDatabaseRecoveryBackup(ctx, tx, target, w.databaseRecovery, time.Time{}); err != nil {
			return err
		}
	}
	var expected [3]int64
	if err := json.Unmarshal(encodedRevisions, &expected); err != nil {
		return err
	}
	revisions, err := inventory.CheckDatabaseRecoveryPlacement(ctx, tx, actor, w.Account, w.Region, target, w.databaseRecovery, beforeWrite)
	if err == nil && revisions != expected {
		return identity.ErrAccountStale
	}
	return err
}

func (s Store) processDatabaseRecovery(ctx context.Context, task mq.Task, w work, client provider.InstanceOperator, scope provider.Scope) (bool, error) {
	recoverer, ok := client.(provider.DatabaseRecoverer)
	if !ok {
		return false, s.endUnavailable(ctx, task, w)
	}
	scope.Kind = provider.DatabaseInstance
	if w.Status == "queued" {
		send, err := recoverer.PrepareDatabaseRecovery(ctx, scope, w.databaseRecovery, w.ID)
		if err != nil || send == nil || ctx.Err() != nil {
			return s.rejectCreationPreflight(ctx, task, w, err)
		}
		return s.dispatchPreparedResource(ctx, task, w, func(ctx context.Context, _ work) (provider.LaunchReceipt, error) {
			return send(ctx)
		})
	}
	canLocateTarget := scope.Provider == provider.TencentCVM && w.databaseRecovery.RecoveryEngine() == "mysql"
	if w.databaseRecovery.BackupID != "" && w.ProviderRequestID == "" {
		return false, s.transition(ctx, task, w.Status, "needs_review", "database_recovery_receipt_unavailable", "")
	}
	if !canLocateTarget && (w.Status == "applying" || w.ProviderRequestID == "" || w.network.resourceID == "") {
		return false, s.transition(ctx, task, w.Status, "needs_review", "database_recovery_receipt_unavailable", "")
	}
	if w.Status == "applying" {
		if err := s.transition(ctx, task, w.Status, "observing", "submission_outcome_unknown", ""); err != nil {
			return false, err
		}
		w.Status = "observing"
	}
	receipt := provider.LaunchReceipt{RequestID: w.ProviderRequestID, ResourceID: w.network.resourceID}
	target, err := recoverer.ObserveDatabaseRecovery(ctx, scope, w.databaseRecovery, w.ID, receipt)
	if err == nil && target.ID != "" {
		if (receipt.ResourceID != "" && target.ID != receipt.ResourceID) ||
			(w.databaseRecovery.DestinationID != "" && target.ID != w.databaseRecovery.DestinationID) ||
			target.ID == w.AssetID || !target.ValidDatabase() ||
			target.Database.Engine != w.databaseRecovery.RecoveryEngine() {
			return false, s.transition(ctx, task, w.Status, "needs_review", "database_recovery_requires_evidence", "")
		}
		return false, s.confirmDatabaseRecovery(ctx, task, w, target)
	}
	if task.Attempts >= task.MaxAttempts || provider.IsFailure(err, provider.InvalidResponse) || provider.IsFailure(err, provider.Unauthorized) {
		return false, s.transition(ctx, task, w.Status, "needs_review", "database_recovery_requires_evidence", "")
	}
	return true, nil
}

func (s Store) confirmDatabaseRecovery(ctx context.Context, task mq.Task, w work, object provider.Object) error {
	const reason = DatabaseRecoveryObserved
	err := s.recordWorkerResult(ctx, task, workerResult{status: "succeeded", reason: reason}, func(ctx context.Context, tx *sql.Tx) error {
		scopeID, err := inventory.LockDatabaseScope(ctx, tx, w.actor.Tenant, w.Account, w.Region)
		if err != nil {
			return err
		}
		current := w
		if err := checkDatabaseRecovery(ctx, tx, &current); err != nil {
			return err
		}
		if !current.databaseRecovery.Equal(w.databaseRecovery) || current.network.resourceID != w.network.resourceID {
			return ErrConflict
		}
		if w.databaseRecovery.DestinationID != "" {
			if w.databaseRecovery.DestinationID != object.ID || w.network.resourceID != object.ID ||
				object.Database.Product != provider.TencentSQLServer {
				return ErrConflict
			}
			return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
		}
		var duplicate bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM cmp_database_recovery_intents
			WHERE (registered_scope_id,provider_resource_id)=($1,$2))`, scopeID, object.ID).Scan(&duplicate)
		if err != nil {
			return err
		}
		if duplicate {
			return ErrConflict
		}
		registered, err := inventory.RegisterCreatedAsset(ctx, tx, w.actor, w.Account, w.Region, provider.DatabaseInstance, w.credential, object)
		if err != nil {
			return err
		}
		var id string
		if err := tx.QueryRowContext(ctx, `UPDATE cmp_database_recovery_intents SET registered_scope_id=$2,provider_resource_id=$3
			WHERE operation_id=$1 AND (provider_resource_id=$3 OR ($4 AND provider_resource_id=''))
			  AND registered_scope_id IS NULL RETURNING operation_id`,
			w.ID, registered, object.ID, (w.binding.Provider == provider.TencentCVM && w.databaseRecovery.RecoveryEngine() == "mysql")).Scan(&id); err != nil {
			return err
		}
		return writeTransition(ctx, tx, w.ID, w.Status, "succeeded", reason, "")
	})
	if errors.Is(err, ErrConflict) || errors.Is(err, identity.ErrForbidden) || errors.Is(err, identity.ErrAccountStale) {
		return s.transition(ctx, task, w.Status, "needs_review", "database_recovery_requires_evidence", "")
	}
	return err
}
