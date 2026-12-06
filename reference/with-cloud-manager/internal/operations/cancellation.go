package operations

import (
	"context"
	"database/sql"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const canceledBeforeDispatch = "canceled_before_dispatch"

var errCancellationQueueChanged = errors.New("operation task enqueued during cancellation")

func (s Store) CancelBeforeDispatch(ctx context.Context, token string, scope identity.Scope, id string) (Operation, error) {
	if !operationKey.MatchString(id) {
		return Operation{}, ErrInvalid
	}
	for range 2 {
		var op Operation
		err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
			actor, err := operationActor(ctx, tx, token, scope, identity.View)
			if err != nil {
				return err
			}
			return cancelBeforeDispatch(ctx, tx, actor, id, &op)
		})
		if !errors.Is(err, errCancellationQueueChanged) {
			if err != nil {
				return Operation{}, err
			}
			return op, nil
		}
	}
	return Operation{}, ErrConflict
}

func cancelBeforeDispatch(ctx context.Context, tx *sql.Tx, actor identity.Scope, id string, op *Operation) error {
	// Workers also lock the task before the operation.
	var taskID, requester string
	err := tx.QueryRowContext(ctx, `SELECT t.id FROM cmp_operation_tasks AS t
		JOIN cmp_instance_operations AS o ON (o.tenant_id,o.operation_id)=(t.tenant_id,t.id)
		WHERE (o.tenant_id,o.project_id,o.operation_id)=($1,$2,$3) AND t.topic IN ($4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42,$43,$44,$45,$46,$47)
		FOR UPDATE OF t`, actor.Tenant, actor.Project, id, topic, powerCorrectionTopic, alibabaClassicListenerRenameTopic, alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic, dnsCNAMETopic, dnsMXTopic, dnsTXTTopic, cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic, cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic, bucketPublicAccessBlockTopic, databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic, databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic, workloadRestartTopic, nodeSchedulingTopic, nodeDrainTopic, cronJobSuspensionTopic, dnsCAATopic, securityRuleIPv6Topic, loadBalancerTLSPolicyTopic, huaweiLoadBalancerTLSPolicyTopic, tencentLoadBalancerTLSPolicyTopic).Scan(&taskID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	const cancellationOperation = ` FROM cmp_instance_operations
		WHERE (tenant_id,project_id,operation_id)=($1,$2,$3)`
	err = scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+",principal_id"+cancellationOperation+" FOR UPDATE",
		actor.Tenant, actor.Project, id), op, &requester)
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrForbidden
	}
	if err != nil {
		return err
	}
	if err := authorizeOperationCancellation(ctx, tx, actor, requester); err != nil {
		return err
	}
	if op.Status == "failed" && op.OutcomeReason == canceledBeforeDispatch {
		return nil
	}
	eligible, err := cancellationEligible(ctx, tx, *op)
	if err != nil {
		return err
	}
	if !eligible {
		return ErrConflict
	}
	if taskID == "" && op.Status == "queued" {
		var exists bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM cmp_operation_tasks
			WHERE (tenant_id,id)=($1,$2) AND topic IN ($3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,$37,$38,$39,$40,$41,$42,$43,$44,$45,$46))`, actor.Tenant, id, topic, powerCorrectionTopic, alibabaClassicListenerRenameTopic, alibabaClassicTargetGroupRenameTopic, alibabaClassicBackendWeightTopic, alibabaClassicBackendDetachTopic, alibabaClassicBackendAttachTopic, dnsCNAMETopic, dnsMXTopic, dnsTXTTopic, cacheBackupTopic, tencentCacheBackupTopic, alibabaCacheBackupTopic, cacheRecoveryTopic, alibabaCacheRecoveryTopic, huaweiCacheRecoveryTopic, alibabaClassicCacheRecoveryTopic, huaweiClusterCacheRecoveryTopic, bucketPublicAccessBlockTopic, databaseBackupTopic, alibabaDatabaseBackupTopic, tencentDatabaseBackupTopic, rdsDatabaseBackupTopic, databaseRecoveryBackupTopic, huaweiDatabaseRecoveryTopic, tencentPostgresRecoveryTopic, alibabaPostgresRecoveryTopic, alibabaSQLServerRecoveryTopic, tencentSQLServerRecoveryTopic, tencentSQLServerPointRecoveryTopic, tencentSQLServerSelectedRecoveryTopic, tencentSQLServerFileRecoveryTopic, tencentSQLServerRegionalRecoveryTopic, tencentSQLServerRegionalPointRecoveryTopic, tencentSQLServerRegionalFileRecoveryTopic, workloadRestartTopic, nodeSchedulingTopic, nodeDrainTopic, cronJobSuspensionTopic, dnsCAATopic, securityRuleIPv6Topic, loadBalancerTLSPolicyTopic, huaweiLoadBalancerTLSPolicyTopic, tencentLoadBalancerTLSPolicyTopic).Scan(&exists)
		if err != nil {
			return err
		}
		// Approval inserted a task before we locked the operation. Retry in task-first order.
		if exists {
			return errCancellationQueueChanged
		}
	}
	if err := writeTransition(ctx, tx, id, op.Status, "failed", canceledBeforeDispatch, ""); err != nil {
		return err
	}
	if taskID != "" {
		if err := finishCanceledTask(ctx, tx, actor.Tenant, taskID); err != nil {
			return err
		}
	}
	if err := auditPreDispatchEnd(ctx, tx, id, actor.Tenant, canceledBeforeDispatch, actor.Principal); err != nil {
		return err
	}
	return scanOperation(tx.QueryRowContext(ctx, "SELECT "+operationFields+cancellationOperation, actor.Tenant, actor.Project, id), op)
}

func authorizeOperationCancellation(ctx context.Context, tx *sql.Tx, actor identity.Scope, requester string) error {
	required := identity.View
	if actor.Principal != requester {
		required = identity.Manage
	}
	_, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, required)
	return err
}

func cancellationEligible(ctx context.Context, tx *sql.Tx, op Operation) (bool, error) {
	if (op.Status != "awaiting_approval" && op.Status != "queued") || op.ProviderRequestID != "" {
		return false, nil
	}
	var unsent bool
	err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT FROM cmp_instance_operation_events WHERE operation_id=$1 AND status IN ('applying','observing')
	)`, op.ID).Scan(&unsent)
	return unsent, err
}

func finishCanceledTask(ctx context.Context, tx *sql.Tx, tenant, taskID string) error {
	_, err := tx.ExecContext(ctx, `WITH finished AS (
		UPDATE cmp_operation_tasks SET status='done',lease_owner=NULL,lease_until=NULL,updated_at=statement_timestamp()
		WHERE (tenant_id,id)=($1,$2) AND status IN ('queued','leased')
		RETURNING id,attempts
	)
	UPDATE cmp_operation_attempts AS a SET finished_at=statement_timestamp(),success=false,reason=$3
	FROM finished AS f WHERE (a.task_id,a.attempt_no)=(f.id,f.attempts) AND a.finished_at IS NULL`,
		tenant, taskID, canceledBeforeDispatch)
	return err
}

func setCancellationCapability(ctx context.Context, tx *sql.Tx, actor identity.Scope, requester string, op *Operation) error {
	if op.Status != "awaiting_approval" && op.Status != "queued" {
		return nil
	}
	if err := authorizeOperationCancellation(ctx, tx, actor, requester); err != nil {
		if errors.Is(err, identity.ErrForbidden) {
			return nil
		}
		return err
	}
	eligible, err := cancellationEligible(ctx, tx, *op)
	op.CanCancelBeforeDispatch = eligible
	return err
}
