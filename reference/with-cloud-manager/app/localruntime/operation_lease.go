package localruntime

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

const longRunningOperationKinds = "'site-kiri','site-postgres-restore','site-postgres-stream-restore','site-mysql-restore','" +
	nativeLNMPReleaseKind + "','" + SiteRecoveryDrillKind + "','" + projectRuntimeInstallKind + "','" + nativeLNMPPackageKind + "','" + nativeLNMPDatabaseKind + "','" + nativeLNMPProvisionKind + "','" + pvcRecoveryKind + "','" + postgresPITRKind + "','" + mysqlPITRKind + "','" + keeperApprovalKind + "','" + chRestoreKind + "','" + cacheAOFRestoreKind + "'"

func (op Operation) continuationMode() string {
	if op.recoveryFilesUnpublished() {
		return publishRecoveryFiles
	}
	if op.nativeReloadInterrupted() {
		return resumeNativeLNMPReload
	}
	if op.nativeLNMPProvisionInterrupted() {
		return resumeNativeLNMPProvision
	}
	return ""
}

func (s Store) claimTargetOperation(ctx context.Context, token string, scope identity.Scope, id string) (OperationWork, error) {
	work := OperationWork{Mode: "idle"}
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, actor identity.Scope) error {
		lease := rand.Text()
		digest := leaseFingerprint(lease)
		// 项目权限事务串行化领取，发布、卷清理和数据库恢复共享项目互斥键。
		op, err := scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations SET
			status='uncertain',lease_hash=$4,observe_after=clock_timestamp()+CASE WHEN plan->>'kind' IN ('`+nativeLNMPReleaseKind+`','`+projectRuntimeInstallKind+`','`+keeperApprovalKind+`','`+chRestoreKind+`','`+cacheAOFRestoreKind+`')
				OR (plan->>'kind' IN ('`+workspaceCopyKind+`','`+workspaceMoveKind+`','`+workspaceRecycleKind+`') AND plan->'size'>to_jsonb($5::bigint))
				OR (plan->>'kind'='`+workspaceArchiveKind+`' AND plan->'size'>to_jsonb(0::bigint))
				THEN interval '3 minutes' WHEN plan->>'kind'='site-project-release' AND plan->>'action' IN ('backup-data','reclaim-data','restore-data','seed-data')
				THEN interval '15 minutes' ELSE interval '30 seconds' END`+operationScope+` AND operation_id=(
			SELECT operation_id FROM cmp_local_operations`+operationScope+` AND status IN ('claimed','uncertain')
				AND (claim_until<=clock_timestamp() OR (status='uncertain' AND plan->>'kind'='site-firewall'
					AND COALESCE(plan->>'manifest','')<>'' AND receipt->>'state'='guarded'))
				AND COALESCE(observe_after,claim_until)<=clock_timestamp()
				AND NOT EXISTS (SELECT 1 FROM cmp_local_operations AS checking
					WHERE (checking.tenant_id,checking.project_id,checking.connector_id)=($1,$2,$3)
						AND checking.status='uncertain' AND checking.observe_after>clock_timestamp())
			ORDER BY COALESCE(observe_after,claim_until),operation_id LIMIT 1
		) RETURNING `+operationFields, scope.Tenant, scope.Project, id, digest, delivery.WorkspaceDownloadLimit))
		if err == nil {
			work = OperationWork{Mode: "observe", Operation: &op, Lease: lease}
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		op, err = scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations AS chosen SET
			status='claimed',lease_hash=$4,claim_until=clock_timestamp()+interval '3 minutes',
			run_until=clock_timestamp()+CASE WHEN chosen.plan->>'kind' IN (`+longRunningOperationKinds+`)
				THEN interval '2 hours' WHEN chosen.plan->>'kind'='site-project-release' AND chosen.plan->>'action' IN ('backup-data','reclaim-data','restore-data','seed-data')
				THEN interval '2 hours' WHEN chosen.plan->>'kind'='`+hostMountKind+`' AND chosen.plan->>'action'='`+restoreThinCrossPool+`'
				THEN interval '2 hours' WHEN chosen.plan->>'action'='pull-image'
					AND (chosen.plan->>'kind'='`+dockerResourceKind+`' OR
						(chosen.plan->>'kind'='`+podmanResourceKind+`' AND COALESCE(chosen.plan->>'manifest','')<>''))
				THEN interval '15 minutes' WHEN chosen.plan->>'kind'='`+siteCertificateBindingKind+`' AND chosen.plan->>'action'='automate'
				THEN interval '10 minutes' WHEN chosen.plan->>'kind'='site-gateway' AND chosen.plan->>'action'='retire'
					AND COALESCE(chosen.plan->>'manifest','')<>''
				THEN interval '15 minutes' WHEN chosen.plan->>'kind'='compose' AND COALESCE(chosen.plan->>'manifest','')<>''
				THEN interval '15 minutes' WHEN chosen.plan->>'kind'='site-firewall' AND COALESCE(chosen.plan->>'manifest','')<>''
				THEN interval '9 minutes' WHEN chosen.plan->>'kind' IN ('`+workspaceUploadKind+`','`+workspaceCopyKind+`','`+workspaceMoveKind+`','`+workspaceRecycleKind+`') AND chosen.plan->'size'>to_jsonb($5::bigint)
					OR (chosen.plan->>'kind'='`+workspaceArchiveKind+`' AND chosen.plan->'size'>to_jsonb(0::bigint))
				THEN interval '15 minutes' ELSE interval '3 minutes' END`+operationScope+` AND operation_id=(
			SELECT candidate.operation_id FROM cmp_local_operations AS candidate
			WHERE (candidate.tenant_id,candidate.project_id,candidate.connector_id)=($1,$2,$3)
				AND candidate.status='approved' AND candidate.approved_until>clock_timestamp()
				AND cmp_operation_recovery_allows(candidate.created_at,true)
				AND 4 > (SELECT count(*) FROM cmp_local_operations AS running
					WHERE (running.tenant_id,running.project_id,running.connector_id)=($1,$2,$3)
					AND running.status='claimed' AND running.claim_until>clock_timestamp())
				AND NOT EXISTS (
					SELECT 1 FROM cmp_local_operations AS active
					WHERE (active.tenant_id,active.project_id,active.connector_id)=($1,$2,$3)
						AND active.status IN ('claimed','uncertain')
						AND (active.lease_hash IS NULL OR cmp_local_operation_target(active.plan)='*'
							OR cmp_local_operation_target(candidate.plan)='*' OR cmp_local_operation_target(active.plan)=cmp_local_operation_target(candidate.plan)))
			ORDER BY candidate.created_at,candidate.operation_id LIMIT 1
		) RETURNING `+operationFields, scope.Tenant, scope.Project, id, digest, delivery.WorkspaceDownloadLimit))
		if err == nil {
			mode := op.continuationMode()
			if mode == "" {
				mode = "execute"
			}
			work = OperationWork{Mode: mode, Operation: &op, Lease: lease}
			return recordOperation(ctx, tx, actor, id, op.ID, "local_operation_claimed")
		}
		if errors.Is(err, ErrMissing) {
			return nil
		}
		return err
	})
	return work, err
}

func leaseFingerprint(lease string) string {
	return digest([]byte(lease))
}

// 续办沿用原操作的首次写授权时间，另用独立摘要标记本次租约已获授权。
func authorizedReloadLease(lease string) string {
	return leaseFingerprint("resume-nginx-reload\x00" + lease)
}

func checkOperationLease(ctx context.Context, tx *sql.Tx, scope identity.Scope, id, key, lease string, op Operation, receipt bool) error {
	var expected sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT lease_hash FROM cmp_local_operations`+operationKey,
		scope.Tenant, scope.Project, id, key).Scan(&expected); err != nil {
		return err
	}
	if !expected.Valid && lease == "" {
		return nil
	}
	if !expected.Valid || len(lease) != 26 {
		return ErrConflict
	}
	match := subtle.ConstantTimeCompare([]byte(expected.String), []byte(leaseFingerprint(lease)))
	if op.Plan.Kind == nativeLNMPReleaseKind {
		authorized := subtle.ConstantTimeCompare([]byte(expected.String), []byte(authorizedReloadLease(lease)))
		if receipt && op.Status == operationClaimed && op.nativeReloadInterrupted() {
			match = authorized
		} else {
			match |= authorized
		}
	}
	if match != 1 {
		return ErrConflict
	}
	return nil
}
