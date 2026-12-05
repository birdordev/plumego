package operations

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type ObservationRetry struct {
	EvidenceRef        string `json:"evidence_ref"`
	ProviderResourceID string `json:"provider_resource_id,omitempty"`
	RepairQueue        bool   `json:"repair_queue,omitempty"`
}

const observationRestarted = "observation_restarted"

func (s Store) RetryCreationObservation(ctx context.Context, token string, scope identity.Scope, id string, request ObservationRetry) (Operation, error) {
	if !operationKey.MatchString(id) || !evidenceReference.MatchString(request.EvidenceRef) ||
		(request.ProviderResourceID != "" && !provider.ValidDNSRecordID(request.ProviderResourceID)) {
		return Operation{}, ErrInvalid
	}
	var op Operation
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := operationActor(ctx, tx, token, scope, identity.Approve)
		if err != nil {
			return err
		}
		queueStatus, err := lockObservationTask(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		var requester string
		var ownership, credential, volumeRevision int64
		err = scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+",principal_id,ownership_revision,credential_revision,volume_revision"+
			" FROM cmp_instance_operations WHERE (operation_id,tenant_id,project_id)=($1,$2,$3) FOR UPDATE", id, actor.Tenant, actor.Project),
			&op, &requester, &ownership, &credential, &volumeRevision)
		if errors.Is(err, sql.ErrNoRows) {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		if requester == actor.Principal {
			return identity.ErrForbidden
		}
		if request.ProviderResourceID != "" && op.Action != createDNSRecord {
			return ErrInvalid
		}
		var priorResourceID string
		var priorRepair bool
		err = tx.QueryRowContext(ctx, `SELECT provider_resource_id,repair_queue FROM cmp_instance_observation_retries
			WHERE (operation_id,reviewer_id,evidence_ref)=($1,$2,$3)`, id, actor.Principal, request.EvidenceRef).Scan(&priorResourceID, &priorRepair)
		if err == nil {
			if priorResourceID != request.ProviderResourceID || priorRepair != request.RepairQueue {
				return ErrConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !supportsObservationRetry(op.Action) || (queueStatus == "" && !request.RepairQueue) {
			return identity.ErrForbidden
		}
		if request.RepairQueue {
			issue, err := observationQueueIssue(ctx, tx, actor, op)
			if err != nil {
				return err
			}
			if issue == "" {
				return ErrConflict
			}
		} else if op.Status != "needs_review" || queueStatus != "done" {
			return ErrConflict
		}
		var access identity.AccountAccess
		instance := requiresInstanceObservationAuthority(op)
		if instance {
			dispatched, dispatchErr := instanceDispatchRecorded(ctx, tx, id)
			if dispatchErr != nil {
				return dispatchErr
			}
			if !dispatched {
				return ErrConflict
			}
			access, err = authorizeInstanceObservation(ctx, tx, actor, op, ownership, credential, volumeRevision)
		} else if op.ResourceKind == provider.BareMetal || op.Action == retireInstance || op.Action == revokeSecurityRule || op.Action == deleteImage || isNetworkDeletion(op.Action) || op.Action == deleteSnapshot || op.Action == rollbackSnapshot || op.Action == releaseElasticIP || isElasticIPBinding(op.Action) || isLoadBalancerMutation(op.Action) || isDNSRecordMutation(op.Action) || op.Action == scaleWorkload || op.Action == restartWorkload || op.Action == setCronJobSuspension || op.Action == setNodeScheduling || op.Action == drainNode || op.Action == renameDatabaseInstance || op.Action == createDatabaseBackup || op.Action == renameCacheInstance || op.Action == createCacheBackup || op.Action == recoverCacheInstance || op.Action == resizeVolume || op.Action == resizeInstance || isBucketSettingMutation(op.Action) || op.Action == releaseVolume {
			access, err = identity.NewStore(tx).AuthorizeAccount(ctx, actor, op.Account, identity.View)
		} else {
			access, err = authorizeLaunchObservation(ctx, tx, actor, op.Account)
		}
		if err != nil {
			return err
		}
		if op.Action == retireInstance {
			if !canObserveRetirement(op, access.Provider) {
				return ErrConflict
			}
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched {
				return ErrConflict
			}
		}
		if op.Action == rollbackSnapshot && (access.Provider != provider.HuaweiECS || op.ProviderRequestID == "") {
			return ErrConflict
		}
		if op.Action == copyImage {
			source, resourceID, err := imageCopyReviewTarget(ctx, tx, actor, op.ID)
			if err != nil {
				return err
			}
			if source.Provider == provider.TencentCVM && resourceID == "" {
				return ErrConflict
			}
			if _, err := tx.ExecContext(ctx, `UPDATE cmp_image_copy_intents SET observation_credential_revision=$2
				WHERE operation_id=$1`, op.ID, source.CredentialRevision); err != nil {
				return err
			}
		}
		query := `UPDATE cmp_instance_launches SET observation_reviewer=$2,
			observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		if isResourceCreation(op.Action) || op.Action == releaseVolume || op.Action == revokeSecurityRule || op.Action == deleteImage || isNetworkDeletion(op.Action) || op.Action == deleteSnapshot || op.Action == rollbackSnapshot || op.Action == releaseElasticIP || isElasticIPBinding(op.Action) {
			query = `UPDATE cmp_network_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4,absence_observations=0,
				binding_observations=0,last_confirmation_attempt=0 WHERE operation_id=$1`
		}
		if op.Action == retireInstance {
			query = `UPDATE cmp_instance_retirement_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4,
				absence_observations=0,last_absence_attempt=0,last_scoped_status_attempt=0 WHERE operation_id=$1`
		}
		if op.Action == enableBucketEncryption {
			query = `UPDATE cmp_bucket_encryption_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == enableBucketPublicAccessBlock {
			query = `UPDATE cmp_bucket_public_access_block_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == setBucketVersioning {
			query = `UPDATE cmp_bucket_versioning_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == resizeInstance {
			query = `UPDATE cmp_instance_resize_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == resizeVolume {
			query = `UPDATE cmp_volume_resize_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == renameDatabaseInstance {
			query = `UPDATE cmp_database_rename_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == recoverDatabaseInstance {
			var asset, engine string
			var fromBackup bool
			if err := tx.QueryRowContext(ctx, `SELECT provider_resource_id,spec ? 'backup_id',COALESCE(spec->>'engine','mysql') FROM cmp_database_recovery_intents
				WHERE operation_id=$1 FOR UPDATE`, id).Scan(&asset, &fromBackup, &engine); err != nil {
				return err
			}
			canLocateTarget := access.Provider == provider.TencentCVM && engine == "mysql"
			validAsset := provider.ValidDatabaseRecoveryInstanceID(access.Provider, engine, asset) || (canLocateTarget && asset == "")
			validReceipt := requestIDPattern.MatchString(op.ProviderRequestID) ||
				(canLocateTarget && !fromBackup && op.ProviderRequestID == "")
			if !validAsset || !validReceipt || access.CredentialRevision != credential {
				return ErrConflict
			}
			query = `UPDATE cmp_database_recovery_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == recoverCacheInstance {
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched || cacheRecoveryTopicFor(access.Provider, false, "") == "" || !provider.ValidCacheBackupSource(access.Provider, op.AssetID) ||
				access.CredentialRevision != credential {
				return ErrConflict
			}
			query = `UPDATE cmp_cache_recovery_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == createDatabaseBackup {
			if err := approveDatabaseBackupObservation(ctx, tx, op, access, credential); err != nil {
				return err
			}
			query = `UPDATE cmp_database_backup_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == createCacheBackup {
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched || !provider.ValidCacheBackupSource(access.Provider, op.AssetID) || access.CredentialRevision != credential {
				return ErrConflict
			}
			if access.Provider == provider.AlibabaECS {
				var hasJobs bool
				if err := tx.QueryRowContext(ctx, `SELECT cardinality(provider_job_ids)>0 FROM cmp_cache_backup_intents
					WHERE operation_id=$1 FOR UPDATE`, id).Scan(&hasJobs); err != nil {
					return err
				}
				if !hasJobs || !requestIDPattern.MatchString(op.ProviderRequestID) {
					return ErrConflict
				}
			}
			query = `UPDATE cmp_cache_backup_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == renameCacheInstance {
			query = `UPDATE cmp_cache_rename_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == setLoadBalancerTLSPolicy {
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched {
				return ErrConflict
			}
			query = `UPDATE cmp_load_balancer_tls_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if isLoadBalancerRename(op.Action) {
			query = `UPDATE cmp_load_balancer_rename_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == setLoadBalancerBackendWeight {
			query = `UPDATE cmp_load_balancer_backend_weight_intents SET observation_reviewer=$2,
      observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == detachLoadBalancerBackend {
			query = `UPDATE cmp_load_balancer_backend_detach_intents SET observation_reviewer=$2,
    observation_membership_revision=$3,observation_credential_revision=$4,absence_observations=0,last_confirmation_attempt=0 WHERE operation_id=$1`
		}
		if op.Action == attachLoadBalancerBackend {
			query = `UPDATE cmp_load_balancer_backend_attach_intents SET observation_reviewer=$2,
    observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == deleteDNSRecord {
			query = `UPDATE cmp_dns_record_deletion_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4,absence_observations=0,last_absence_attempt=0 WHERE operation_id=$1`
		}
		if op.Action == updateDNSRecord {
			query = `UPDATE cmp_dns_record_update_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == setDNSRecordStatus {
			query = `UPDATE cmp_dns_record_status_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == scaleWorkload {
			query = `UPDATE cmp_workload_scale_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == restartWorkload {
			query = `UPDATE cmp_workload_restart_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == drainNode {
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched {
				return ErrConflict
			}
			query = `UPDATE cmp_node_drain_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == setCronJobSuspension {
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched {
				return ErrConflict
			}
			query = `UPDATE cmp_cronjob_suspension_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == setNodeScheduling {
			dispatched, err := instanceDispatchRecorded(ctx, tx, id)
			if err != nil {
				return err
			}
			if !dispatched {
				return ErrConflict
			}
			query = `UPDATE cmp_node_scheduling_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.Action == createDNSRecord {
			var evidenceID string
			if err := tx.QueryRowContext(ctx, `SELECT record_id FROM cmp_dns_record_creation_intents
				WHERE operation_id=$1 FOR UPDATE`, id).Scan(&evidenceID); err != nil {
				return err
			}
			if request.ProviderResourceID != "" && (access.Provider != provider.AlibabaECS ||
				(evidenceID != "" && evidenceID != request.ProviderResourceID)) {
				return ErrConflict
			}
			if access.Provider == provider.AlibabaECS && evidenceID == "" {
				if request.ProviderResourceID == "" {
					return ErrConflict
				}
				if _, err := tx.ExecContext(ctx, `UPDATE cmp_dns_record_creation_intents SET reviewed_record_id=$2
					WHERE operation_id=$1`, id, request.ProviderResourceID); err != nil {
					return err
				}
			}
			query = `UPDATE cmp_dns_record_creation_intents SET observation_reviewer=$2,
				observation_membership_revision=$3,observation_credential_revision=$4 WHERE operation_id=$1`
		}
		if op.ResourceKind == provider.BareMetal {
			if _, err := inventory.ResolveBareMetalObservation(ctx, tx, actor, op.Account, op.Region, op.AssetID); err != nil {
				return err
			}
		} else if !instance {
			if _, err := tx.ExecContext(ctx, query, id, actor.Principal,
				access.MembershipRevision, access.CredentialRevision); err != nil {
				return err
			}
		}
		if op.Action == retireInstance {
			readback := op
			readback.Status = "observing"
			if err := checkInstanceRetirement(ctx, tx, &work{Operation: readback, actor: actor, ownership: ownership, credential: credential}); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_instance_observation_retries
			(operation_id,tenant_id,reviewer_id,evidence_ref,membership_revision,credential_revision,provider_resource_id,repair_queue)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, actor.Tenant, actor.Principal, request.EvidenceRef,
			access.MembershipRevision, access.CredentialRevision, request.ProviderResourceID, request.RepairQueue); err != nil {
			return err
		}
		reason := observationRestarted
		if instance {
			if err := bindInstanceObservation(ctx, tx, id, actor.Principal, request.EvidenceRef); err != nil {
				return err
			}
			reason = powerObservationRestarted
			switch {
			case op.Action == "delete":
				reason = deletionObservationRestarted
				if preservesDeletionDisks(access.Provider) {
					if _, err := tx.ExecContext(ctx, `UPDATE cmp_instance_deletion_preservation SET complete_rounds=0,last_complete_attempt=0
						WHERE operation_id=$1`, id); err != nil {
						return err
					}
				}
			case volumeAction(op.Action):
				reason = volumeObservationRestarted
			}
		}
		if request.RepairQueue || instance || op.Action == restartWorkload || op.Action == setCronJobSuspension || op.Action == setNodeScheduling || op.Action == drainNode || (op.Action == retireInstance && access.Provider == provider.TencentCVM) {
			if err := s.repairObservationTask(ctx, tx, actor, op, access.Provider, queueStatus == ""); err != nil {
				return err
			}
			if request.RepairQueue {
				reason = observationQueueRestarted
			}
		} else if _, err := tx.ExecContext(ctx, `UPDATE cmp_operation_tasks SET status='queued',attempts=0,available_at=statement_timestamp(),
			updated_at=statement_timestamp(),lease_owner=NULL,lease_until=NULL WHERE id=$1`, id); err != nil {
			return err
		}
		if err := writeTransition(ctx, tx, id, op.Status, "observing", reason, ""); err != nil {
			return err
		}
		return scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+" FROM cmp_instance_operations WHERE operation_id=$1", id), &op)
	})
	if err != nil {
		return Operation{}, err
	}
	return op, nil
}
