package operations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

var errOperationWriteDenied = errors.New("operation request blocked before transmission")

func checkWorkloadAdmissionVersion(ctx context.Context, tx *sql.Tx, target inventory.MutationTarget, asset, expected string) error {
	if expected == "" {
		return nil
	}
	version, err := inventory.ReadWorkloadScaleClusterVersion(ctx, tx, target, asset)
	if err == nil && version.Version != expected {
		return identity.ErrAccountStale
	}
	return err
}

func (s Store) workloadDispatch(task mq.Task, intent work, version string) provider.WorkloadDispatch {
	if intent.binding.Provider != provider.KubernetesSite {
		version = ""
	}
	return provider.WorkloadDispatch{
		KubernetesVersion: version,
		BeforeWrite: func(ctx context.Context) error {
			return s.authorizeOperationWrite(ctx, task, intent)
		},
	}
}

func (s Store) authorizeOperationWrite(ctx context.Context, task mq.Task, intent work) error {
	err := s.withLease(ctx, task, func(tx *sql.Tx) error {
		var admittedAt time.Time
		err := tx.QueryRowContext(ctx, `SELECT created_at FROM cmp_instance_operations
			WHERE (operation_id,tenant_id)=($1,$2) AND status='applying' FOR UPDATE`, task.ID, task.TenantID).Scan(&admittedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return mq.ErrLeaseLost
		}
		if err != nil {
			return err
		}
		if err := checkOperationDispatchPolicy(ctx, tx, &intent); err != nil {
			return err
		}
		// Keep the queued record as the basis for the write recheck and confirm the intent already preflighted by the adapter.
		current := intent
		current.bareMetalDeployment = false
		if err := checkOperationTarget(ctx, tx, &current); err != nil {
			return err
		}
		if current.bareMetalDeployment != intent.bareMetalDeployment ||
			current.bucketVersioning != intent.bucketVersioning || current.bucketEncryptionLocation != intent.bucketEncryptionLocation ||
			current.bucketPublicAccessBlock != intent.bucketPublicAccessBlock ||
			current.databaseBackup != intent.databaseBackup || !current.databaseRecovery.Equal(intent.databaseRecovery) ||
			current.cacheBackup != intent.cacheBackup || current.cacheBackupProvider != intent.cacheBackupProvider ||
			current.cacheRecovery != intent.cacheRecovery || current.cacheRecoveryToken != intent.cacheRecoveryToken ||
			current.cacheRecoveryBatchDigest != intent.cacheRecoveryBatchDigest ||
			(intent.NodeSchedulingIntent != nil && (current.NodeSchedulingIntent == nil || *current.NodeSchedulingIntent != *intent.NodeSchedulingIntent)) {
			return ErrConflict
		}
		if intent.Action == scaleWorkload || intent.Action == restartWorkload {
			if current.workloadScale != intent.workloadScale || current.workloadScaleVersion != intent.workloadScaleVersion ||
				(intent.WorkloadRestartIntent != nil && (current.WorkloadRestartIntent == nil || *current.WorkloadRestartIntent != *intent.WorkloadRestartIntent)) {
				return ErrConflict
			}
			binding, err := identity.NewStore(tx).CloudAccountBinding(ctx, intent.actor.Tenant, intent.Account)
			if err != nil {
				return err
			}
			if binding != intent.binding {
				return identity.ErrAccountStale
			}
		}
		var allowed bool
		if err := tx.QueryRowContext(ctx, `SELECT cmp_operation_recovery_allows($1,true)`, admittedAt).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return ErrConflict
		}
		if current.cacheRecovery.DestinationID != "" {
			return consumeCacheRecoveryDestination(ctx, tx, current.ID)
		}
		return nil
	})
	if err != nil {
		return errors.Join(errOperationWriteDenied, err)
	}
	return nil
}
