package operations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/birdordev/plumego/x/messaging/mq"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
)

const ObservationQueueRepairMigration = "0154_operation_observation_queue_repair"

const observationQueueRestarted = "queue_observation_restarted"

func supportsObservationRetry(action string) bool {
	switch action {
	case "start", "stop", "reboot", "delete", "attach-volume", "detach-volume", "create", "create-network", "create-subnet", "create-security-group", "create-security-group-rule",
		"create-elastic-ip", createVolume, "create-snapshot", "delete-snapshot", "restore-snapshot", "rollback-snapshot", "create-image",
		"copy-image", "delete-image", "delete-network", "delete-subnet", "delete-security-group", "revoke-security-group-rule",
		"release-elastic-ip", "bind-elastic-ip", "unbind-elastic-ip", "rename-load-balancer", "rename-load-balancer-listener",
		"rename-load-balancer-target-group", setLoadBalancerTLSPolicy, "set-load-balancer-backend-weight", "detach-load-balancer-backend", "attach-load-balancer-backend",
		setDNSRecordStatus, createDNSRecord, deleteDNSRecord, updateDNSRecord, scaleWorkload, restartWorkload, setCronJobSuspension, setNodeScheduling, drainNode, renameDatabaseInstance, recoverDatabaseInstance, createDatabaseBackup, renameCacheInstance, createCacheBackup, recoverCacheInstance,
		resizeVolume, resizeInstance, setBucketVersioning, enableBucketEncryption, enableBucketPublicAccessBlock, releaseVolume, "retire-instance", "power-on-bare-metal", "shutdown-bare-metal", "stage-bare-metal-pxe", "cancel-bare-metal-pxe":
		return true
	default:
		return false
	}
}

func lockObservationTask(ctx context.Context, tx *sql.Tx, actor identity.Scope, id string) (string, error) {
	var status string
	err := tx.QueryRowContext(ctx, `SELECT t.status FROM cmp_operation_tasks AS t
		JOIN cmp_instance_operations AS o ON (t.tenant_id,t.id)=(o.tenant_id,o.operation_id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3) AND t.topic IN ($4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42,$43,$44,$45,$46,$47,$48,$49,$50,$51,$52) FOR UPDATE OF t`,
		actor.Tenant, actor.Project, id, topic, powerCorrectionTopic, deletionObservationTopic, volumeObservationTopic,
		alibabaDeletionObservationTopic, tencentRetirementObservationTopic, huaweiDeletionObservationTopic, alibabaClassicListenerRenameTopic, alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic, dnsCNAMETopic, dnsMXTopic, dnsTXTTopic, cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic, cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic, bucketPublicAccessBlockTopic, databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic, databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic, workloadRestartTopic, nodeSchedulingTopic, nodeDrainTopic, cronJobSuspensionTopic, dnsCAATopic, securityRuleIPv6Topic, loadBalancerTLSPolicyTopic, huaweiLoadBalancerTLSPolicyTopic, tencentLoadBalancerTLSPolicyTopic).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return status, err
}

func observationQueueIssue(ctx context.Context, tx *sql.Tx, actor identity.Scope, op Operation) (string, error) {
	if (op.Status != "applying" && op.Status != "observing") || !supportsObservationRetry(op.Action) {
		return "", nil
	}
	var reason string
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT issue_reason FROM cmp_operation_queue_snapshot
		WHERE (tenant_id,project_id,operation_id)=($1,$2,$3) AND issue='anomaly'),'')`, actor.Tenant, actor.Project, op.ID).Scan(&reason)
	return reason, err
}

func (s Store) repairObservationTask(ctx context.Context, tx *sql.Tx, actor identity.Scope, op Operation, providerName string, missing bool) error {
	if missing {
		// A missing task reuses the original operation ID. A primary-key conflict means the queue changed or the coordinates conflict.
		if err := s.enqueue(ctx, tx, actor.Tenant, op); err != nil {
			if errors.Is(err, mq.ErrDuplicateTask) {
				return ErrConflict
			}
			return err
		}
	}
	var observationTopic string
	switch {
	case op.Action == retireInstance && providerName == provider.TencentCVM:
		observationTopic = tencentRetirementObservationTopic
	case op.Action == "delete" && providerName == provider.AlibabaECS:
		observationTopic = alibabaDeletionObservationTopic
	case op.Action == "delete" && providerName == provider.HuaweiECS:
		observationTopic = huaweiDeletionObservationTopic
	case op.Action == "delete":
		observationTopic = deletionObservationTopic
	case volumeAction(op.Action):
		observationTopic = volumeObservationTopic
	}
	var queueTopic string
	if op.Action == createDatabaseBackup || op.Action == recoverDatabaseInstance {
		var err error
		queueTopic, err = operationTaskTopic(ctx, tx, op)
		if err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `WITH previous AS (
		SELECT COALESCE(max(attempt_no),0) AS last_attempt FROM cmp_operation_attempts WHERE task_id=$1
	)
	UPDATE cmp_operation_tasks AS t SET status='queued',payload=convert_to(t.id,'UTF8'),
		topic=COALESCE(NULLIF($11::text,''),t.topic),
		attempts=GREATEST(t.attempts,p.last_attempt),max_attempts=GREATEST(t.attempts,p.last_attempt)+$4,
		available_at=statement_timestamp(),updated_at=statement_timestamp(),lease_owner=NULL,lease_until=NULL,expires_at=NULL
	FROM previous AS p WHERE (t.id,t.tenant_id)=($1,$2) AND t.topic IN ($3,$5,$6,$7,$8,$9,$10,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42,$43,$44,$45,$46,$47,$48,$49,$50,$51,$52,$53)`,
		op.ID, actor.Tenant, topic, operationAttemptBudget(op.Action, queueTopic), powerCorrectionTopic, deletionObservationTopic, volumeObservationTopic,
		alibabaDeletionObservationTopic, tencentRetirementObservationTopic, huaweiDeletionObservationTopic, observationTopic, alibabaClassicListenerRenameTopic, alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic, dnsCNAMETopic, dnsMXTopic, dnsTXTTopic, cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic, cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic, bucketPublicAccessBlockTopic, databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic, databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic, workloadRestartTopic, nodeSchedulingTopic, nodeDrainTopic, cronJobSuspensionTopic, dnsCAATopic, securityRuleIPv6Topic, loadBalancerTLSPolicyTopic, huaweiLoadBalancerTLSPolicyTopic, tencentLoadBalancerTLSPolicyTopic)
	return err
}
