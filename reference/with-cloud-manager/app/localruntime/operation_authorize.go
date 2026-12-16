package localruntime

import (
	"context"
	"database/sql"
	"errors"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/identity"
)

func (s Store) AuthorizeOperation(ctx context.Context, token string, scope identity.Scope, id, key, fingerprint string) (Operation, error) {
	return s.authorizeOperationWrite(ctx, token, scope, id, key, operationLeaseInput{SHA256: fingerprint})
}

type operationLeaseInput struct {
	SHA256 string `json:"sha256"`
	Lease  string `json:"lease,omitempty"`
	Mode   string `json:"mode,omitempty"`
}

func (s Store) authorizeOperationWrite(ctx context.Context, token string, scope identity.Scope, id, key string, input operationLeaseInput) (Operation, error) {
	if !validSHA(input.SHA256) {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, actor identity.Scope) error {
		op, err := authorizeActiveOperation(ctx, tx, scope, id, key, input, false)
		if err != nil {
			return err
		}
		if input.Lease != "" && op.WriteAuthorizedAt == nil {
			op, err = scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations SET dispatch_at=clock_timestamp()`+
				operationKey+` RETURNING `+operationFields, scope.Tenant, scope.Project, id, key))
			if err != nil {
				return err
			}
			if err := recordOperation(ctx, tx, actor, id, op.ID, "local_operation_write_authorized"); err != nil {
				return err
			}
		}
		if input.Mode == resumeNativeLNMPReload {
			result, err := tx.ExecContext(ctx, `UPDATE cmp_local_operations SET lease_hash=$5`+operationKey+
				` AND lease_hash=$6`, scope.Tenant, scope.Project, id, key, authorizedReloadLease(input.Lease), leaseFingerprint(input.Lease))
			if err != nil {
				return err
			}
			updated, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if updated == 1 {
				if err := recordOperation(ctx, tx, actor, id, op.ID, "local_operation_nginx_reload_resume_authorized"); err != nil {
					return err
				}
			}
		}
		if input.Mode == publishRecoveryFiles {
			if err := recordOperation(ctx, tx, actor, id, op.ID, "local_operation_recovery_files_authorized"); err != nil {
				return err
			}
		}
		result = op
		return nil
	})
	return result, err
}

func (s Store) renewOperation(ctx context.Context, token string, scope identity.Scope, id, key string, input operationLeaseInput) (Operation, error) {
	if !validSHA(input.SHA256) || len(input.Lease) != 26 {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, _ identity.Scope) error {
		op, err := authorizeActiveOperation(ctx, tx, scope, id, key, input, true)
		if err != nil {
			return err
		}
		if !op.Plan.renewable() {
			return ErrConflict
		}
		result, err = scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations
			SET claim_until=LEAST(run_until,clock_timestamp()+interval '3 minutes')`+operationKey+
			` AND clock_timestamp()<claim_until AND run_until IS NOT NULL RETURNING `+operationFields,
			scope.Tenant, scope.Project, id, key))
		if errors.Is(err, ErrMissing) {
			return ErrConflict
		}
		return err
	})
	return result, err
}

func authorizeActiveOperation(ctx context.Context, tx *sql.Tx, scope identity.Scope, id, key string, input operationLeaseInput, renewal bool) (Operation, error) {
	op, err := readOperation(ctx, tx, scope, id, key)
	if err != nil {
		return Operation{}, err
	}
	if op.Status != operationClaimed || op.Plan.SHA256 != input.SHA256 || op.ClaimUntil == nil ||
		op.ApprovedUntil == nil || op.Approver == "" || op.Requester == op.Approver {
		return Operation{}, ErrConflict
	}
	if input.Mode != op.continuationMode() {
		return Operation{}, ErrConflict
	}
	if op.Plan.requiresOperationManager() && input.Lease == "" {
		return Operation{}, ErrConflict
	}
	if err := checkSiteRecoveryProtection(op.Plan); err != nil {
		return Operation{}, err
	}
	if err := checkOperationLease(ctx, tx, scope, id, key, input.Lease, op, false); err != nil {
		return Operation{}, err
	}
	allowStarted := renewal || op.Plan.projectReleaseBound() && (op.Plan.Action == delivery.ProjectDataRestore || op.Plan.Action == delivery.ProjectDataSeed) || op.Plan.Kind == pvcRecoveryKind || op.Plan.Kind == postgresPITRKind || op.Plan.Kind == mysqlPITRKind || op.Plan.Kind == keeperApprovalKind || op.Plan.Kind == chRestoreKind || op.Plan.Kind == cacheAOFRestoreKind
	var authorized bool
	err = tx.QueryRowContext(ctx, `SELECT cmp_operation_recovery_allows(created_at,true)
		AND clock_timestamp()<claim_until AND (clock_timestamp()<approved_until OR ($5 AND dispatch_at IS NOT NULL))
		FROM cmp_local_operations`+operationKey, scope.Tenant, scope.Project, id, key, allowStarted).Scan(&authorized)
	if err != nil {
		return Operation{}, err
	}
	if !authorized {
		return Operation{}, ErrConflict
	}
	identityStore := identity.NewStore(tx)
	approval := scope
	approval.Principal = op.Approver
	if _, err := identityStore.AuthorizeProject(ctx, approval, identity.Approve); err != nil {
		return Operation{}, err
	}
	requester := scope
	requester.Principal = op.Requester
	permission := identity.Execute
	if op.Plan.workspaceWrite() {
		if err := checkWorkspaceApproval(ctx, tx, scope, id, op, op.Approver); err != nil {
			return Operation{}, err
		}
	} else {
		if op.Plan.requiresOperationManager() {
			permission = identity.Manage
		}
		if _, err := identityStore.AuthorizeProject(ctx, requester, permission); err != nil {
			return Operation{}, err
		}
	}
	if err := checkRegistryPullPolicy(ctx, tx, scope, id, op.Plan); err != nil {
		return Operation{}, err
	}
	// A dispatched cross-pool copy withdraws its ready plan once the target exists.
	continuingCrossPoolCopy := renewal && op.WriteAuthorizedAt != nil && op.Plan.Kind == hostMountKind && op.Plan.Action == restoreThinCrossPool
	if op.Plan.snapshotBound() && !continuingCrossPoolCopy {
		if err := checkSnapshotOperationCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == workspaceEditKind {
		if err := checkWorkspaceEditReady(ctx, tx, scope, id, op); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == workspaceRecycleKind || op.Plan.Kind == workspaceCopyKind ||
		op.Plan.Kind == workspaceMoveKind || op.Plan.Kind == workspaceArchiveKind {
		if err := checkWorkspaceActionReady(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == workspaceUploadKind {
		if err := checkWorkspaceUploadReady(ctx, tx, scope, id, op); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == siteCertificateBindingKind {
		if err := checkCertificateOperationCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.composeCatalogBound() {
		if err := checkComposeCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.gatewayReleaseBound() {
		if err := checkGatewayReleaseCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.firewallBound() {
		if err := checkFirewallCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == nativeReclaimCancelKind {
		if err := checkNativeReclaimCancel(ctx, tx, scope, id, op.Plan, true); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == nativeLNMPProvisionKind {
		if err := checkNativeLNMPProvisionCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == nativeLNMPDatabaseKind {
		if err := checkNativeLNMPDatabaseCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.Kind == nativeLNMPPackageKind {
		if err := checkNativeLNMPPackageCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.runtimeInstallBound() {
		if err := checkProjectRuntimeCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.containerLifecycleCatalogBound() {
		if err := checkContainerLifecycleCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if op.Plan.engineResourceCatalogBound() {
		if err := checkEngineResourceCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	// 隔离后目录会撤下，续租仍由原授权、审批身份和执行租约约束。
	detachedReclaimRenewal := renewal && op.WriteAuthorizedAt != nil && op.Plan.Action == delivery.ProjectDataReclaim
	if op.Plan.projectReleaseBound() && !detachedReclaimRenewal {
		if err := checkProjectReleaseCatalog(ctx, tx, scope, id, op.Plan); err != nil {
			return Operation{}, err
		}
	}
	if target, bound := op.Plan.pvcRecoveryCatalogTarget(); bound {
		if err := checkPVCRecoveryCatalog(ctx, tx, scope, id, target); err != nil {
			return Operation{}, err
		}
	}
	if target, bound := op.Plan.clickHouseCatalogTarget(); bound {
		if err := checkClickHouseCatalog(ctx, tx, scope, id, target); err != nil {
			return Operation{}, err
		}
	}
	if target, bound := op.Plan.cacheAOFCatalogTarget(); bound {
		if err := checkCacheAOFCatalog(ctx, tx, scope, id, target); err != nil {
			return Operation{}, err
		}
	}
	if target, bound := op.Plan.siteRecoveryCatalogTarget(); bound {
		if err := checkSiteRecoveryCatalog(ctx, tx, scope, id, target); err != nil {
			return Operation{}, err
		}
	}
	if target, bound := op.Plan.pitrCatalogTarget(); bound {
		if err := checkPITRCatalog(ctx, tx, scope, id, target); err != nil {
			return Operation{}, err
		}
	}
	return op, nil
}
