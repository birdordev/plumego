package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

func (s Store) ClaimOperation(ctx context.Context, token string, scope identity.Scope, id string) (OperationWork, error) {
	work := OperationWork{Mode: "idle"}
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, actor identity.Scope) error {
		op, err := scanOperation(tx.QueryRowContext(ctx, `SELECT `+operationFields+` FROM cmp_local_operations`+
			operationScope+` AND status IN ('claimed','uncertain')
			ORDER BY (lease_hash IS NOT NULL) DESC,created_at,operation_id LIMIT 1`, scope.Tenant, scope.Project, id))
		if err == nil {
			var elapsed bool
			if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()>=claim_until AND lease_hash IS NULL FROM cmp_local_operations`+operationKey,
				scope.Tenant, scope.Project, id, op.ID).Scan(&elapsed); err != nil {
				return err
			}
			if elapsed {
				work = OperationWork{Mode: "observe", Operation: &op}
			}
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		op, err = scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations SET
			status='claimed',claim_until=clock_timestamp()+interval '3 minutes'`+operationScope+` AND operation_id=(
			SELECT operation_id FROM cmp_local_operations`+operationScope+` AND status='approved'
			AND plan->>'kind' NOT IN ('site-kiri','workspace-text-edit','workspace-recycle','workspace-blob-upload','site-firewall','`+siteQuarantineKind+`','workspace-move','workspace-archive','`+podmanResourceKind+`','`+dockerResourceKind+`','`+siteCertificateBindingKind+`','`+nativeLNMPReleaseKind+`','`+SiteRecoveryDrillKind+`','`+projectRuntimeInstallKind+`','`+nativeLNMPPackageKind+`','`+nativeLNMPDatabaseKind+`','`+nativeLNMPProvisionKind+`','`+nativeReclaimCancelKind+`','`+containerLifecycleKind+`','`+pvcRecoveryKind+`','`+postgresPITRKind+`','`+mysqlPITRKind+`','`+keeperApprovalKind+`','`+chRestoreKind+`','`+cacheAOFRestoreKind+`')
			AND NOT (plan->>'kind'='site-gateway' AND plan->>'action' IN ('apply','adopt','retire') AND COALESCE(plan->>'manifest','')<>'')
			AND NOT (plan->>'kind' IN ('compose','`+composeVolumeKind+`') AND COALESCE(plan->>'manifest','')<>'')
			AND NOT (plan->>'kind'='site-project-release' AND COALESCE(plan->>'manifest','')<>'')
			AND NOT (plan->>'kind'='site-systemd' AND COALESCE(plan->>'resource','')<>'')
			AND plan->>'kind' NOT IN ('site-process','site-mount')
			AND approved_until>clock_timestamp() AND cmp_operation_recovery_allows(created_at,true) ORDER BY created_at,operation_id LIMIT 1
		) RETURNING `+operationFields, scope.Tenant, scope.Project, id))
		if errors.Is(err, ErrMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		work = OperationWork{Mode: "execute", Operation: &op}
		return recordOperation(ctx, tx, actor, id, op.ID, "local_operation_claimed")
	})
	return work, err
}

func (s Store) RecordOperation(ctx context.Context, token string, scope identity.Scope, id, key string, receipt OperationReceipt) (Operation, error) {
	return s.recordOperationReceipt(ctx, token, scope, id, key, "", receipt)
}

func (s Store) recordOperationReceipt(ctx context.Context, token string, scope identity.Scope, id, key, lease string, receipt OperationReceipt) (Operation, error) {
	var result Operation
	err := s.withAgent(ctx, token, scope, id, func(tx *sql.Tx, actor identity.Scope) error {
		current, err := readOperation(ctx, tx, scope, id, key)
		if err != nil {
			return err
		}
		if err := checkOperationLease(ctx, tx, scope, id, key, lease, current, true); err != nil {
			return err
		}
		if !current.Plan.acceptsReceipt(receipt) {
			return ErrConflict
		}
		if proof := receipt.ProjectDataRestore; proof != nil {
			now := time.Now()
			if proof.OperationID != current.ID || lease == "" || current.WriteAuthorizedAt == nil ||
				proof.StartedAt.Before(current.CreatedAt.Add(-time.Minute)) || proof.ReadBackAt.After(now.Add(time.Minute)) {
				return ErrConflict
			}
		}
		if receipt.CertificateIssued != nil && !current.Plan.freshSelfSignedEvidence(receipt.CertificateIssued, time.Now()) &&
			(current.Receipt == nil || !current.Receipt.same(receipt)) {
			return ErrConflict
		}
		if receipt.CertificateACME != nil && !receipt.CertificateACME.ExpiresAt.After(time.Now()) &&
			(current.Receipt == nil || !current.Receipt.same(receipt)) {
			return ErrConflict
		}
		if receipt.Recovery != nil {
			report, valid := current.checkRecoveryEvidence(receipt, time.Now())
			if !valid {
				return ErrConflict
			}
			receipt.Recovery = report
		}
		if receipt.CacheAOFRestore != nil {
			report, valid := current.checkCacheAOFEvidence(receipt, time.Now())
			if !valid {
				return ErrConflict
			}
			receipt.CacheAOFRestore = report
		}
		if receipt.ClickHouseRestore != nil {
			report, valid := current.checkClickHouseRestoreEvidence(receipt, time.Now())
			if !valid || lease == "" {
				return ErrConflict
			}
			receipt.ClickHouseRestore = report
		}
		if receipt.Keeper != nil {
			report, valid := current.checkKeeperEvidence(receipt, time.Now())
			if !valid || lease == "" {
				return ErrConflict
			}
			receipt.Keeper = report
		}
		if receipt.MySQLPITR != nil {
			report, valid := current.checkMySQLPITREvidence(receipt, time.Now())
			if !valid || lease == "" {
				return ErrConflict
			}
			receipt.MySQLPITR = report
		}
		if receipt.PostgresPITR != nil {
			report, valid := current.checkPostgresPITREvidence(receipt, time.Now())
			if !valid || lease == "" {
				return ErrConflict
			}
			receipt.PostgresPITR = report
		}
		if proof := receipt.NativeLNMPProvision; proof != nil {
			summary, valid := current.Plan.nativeLNMPProvisionPlan()
			if !valid || lease == "" || current.WriteAuthorizedAt == nil || !summary.AcceptsEvidence(current.ID, *proof) {
				return ErrConflict
			}
		}
		if receipt.State == nativeReclaimCancelNotDispatched &&
			(current.Status != operationUncertain || lease == "" || current.WriteAuthorizedAt != nil) {
			return ErrConflict
		}
		if proof := receipt.NativeReclaim; proof != nil &&
			(lease == "" || current.WriteAuthorizedAt == nil || proof.State != "cancelled" || !current.Plan.matchesReclaimObservation(*proof)) {
			return ErrConflict
		}
		reloadPending := current.Plan.nativeReloadPending(receipt.State)
		if reloadPending && current.Status != operationUncertain {
			return ErrConflict
		}
		lnmpPending := current.Plan.nativeLNMPProvisionPending(receipt.State) || reloadPending
		if lnmpPending && (lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if receipt.State == nativeLNMPProvisionNotDispatched &&
			(current.Status != operationUncertain || lease == "" || current.WriteAuthorizedAt != nil) {
			return ErrConflict
		}
		if proof := receipt.NativeLNMPDatabase; proof != nil &&
			(lease == "" || current.WriteAuthorizedAt == nil || proof.Operation != current.ID) {
			return ErrConflict
		}
		if receipt.PVCRecovery != nil {
			report, valid := current.checkPVCRecoveryEvidence(receipt, time.Now())
			if !valid || lease == "" {
				return ErrConflict
			}
			receipt.PVCRecovery = report
		}
		guarded := current.Plan.firewallBound() && receipt.Status == operationUncertain && receipt.State == firewallGuarded
		recoveryPending := receipt.Status == operationUncertain && receipt.State == recoveryFilesPending
		if recoveryPending && (current.Status != operationUncertain || lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if current.recoveryFilesUnpublished() && !recoveryPending && receipt.Recovery == nil {
			return ErrConflict
		}
		if (current.Plan.Kind == firewallChangeKind || current.Plan.Kind == nativeLNMPReleaseKind || current.Plan.Kind == siteCertificateBindingKind || current.Plan.projectReleaseBound()) && (receipt.Status == operationSucceeded || current.Plan.rollbackObserved(receipt.State) || guarded) &&
			(lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if (current.Plan.composeCatalogBound() || current.Plan.Kind == workspaceMoveKind || current.Plan.Kind == workspaceArchiveKind || current.Plan.Kind == podmanResourceKind || current.Plan.Kind == dockerResourceKind ||
			current.Plan.Kind == projectRuntimeInstallKind || current.Plan.Kind == nativeLNMPPackageKind || current.Plan.Kind == containerLifecycleKind || current.Plan.Kind == siteQuarantineKind || current.Plan.gatewayReleaseBound()) &&
			receipt.Status == operationSucceeded && (lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if (current.Plan.Kind == SiteRecoveryDrillKind && (receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed) ||
			current.Plan.snapshotBound() && receipt.Status == operationSucceeded) &&
			(lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if current.Receipt != nil && current.Receipt.same(receipt) && (!lnmpPending || current.Status == operationUncertain) {
			result = current
			return nil
		}
		if proof := receipt.NativeLNMPRelease; proof != nil && proof.ObservationOnly != (current.Status == operationUncertain) {
			return ErrConflict
		}
		if proof := receipt.NativeLNMPProvision; proof != nil {
			switch current.Status {
			case operationUncertain:
				if !proof.Release.ObservationOnly {
					return ErrConflict
				}
			case operationClaimed:
				if proof.Release.ObservationOnly && !current.nativeLNMPProvisionInterrupted() {
					return ErrConflict
				}
			}
		}
		if receipt.State == gatewayReleaseReverted &&
			(lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if receipt.State == composeVersionMismatch && (lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if (receipt.State == composeDeploymentFailed || receipt.State == composeImagePreparationFailed) &&
			(current.Status != operationClaimed || lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		if (receipt.State == mountNotSent || receipt.State == processNotSent || receipt.State == serviceNotDispatched ||
			receipt.State == runtimeInstallNotDispatched || receipt.State == containerLifecycleNotDispatched ||
			receipt.State == pvcRecoveryNotDispatched || receipt.State == postgresPITRNotDispatched || receipt.State == mysqlPITRNotDispatched || receipt.State == keeperNotDispatched || receipt.State == chRestoreNotDispatched || receipt.State == firewallNotDispatched || receipt.State == quarantineNotDispatched || receipt.State == gatewayReleaseNotDispatched) &&
			(current.Status != operationUncertain || lease == "" || current.WriteAuthorizedAt != nil) {
			return ErrConflict
		}
		if (receipt.State == projectDataReclaimNotStarted || receipt.State == projectDataRestoreNotPublished || receipt.State == projectDataSeedNotPublished) &&
			(current.Status != operationUncertain || lease == "" || current.WriteAuthorizedAt == nil) {
			return ErrConflict
		}
		observedRejection := receipt.Status == operationRejected && current.Plan.rejectionObserved(receipt.State) &&
			current.Status == operationUncertain && lease != ""
		if current.Status != operationClaimed &&
			(current.Status != operationUncertain || receipt.Status != operationSucceeded && !observedRejection && !guarded && !recoveryPending && !lnmpPending) {
			return ErrConflict
		}
		if receipt.Status == operationRejected && !observedRejection {
			var active bool
			if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()<$1`, current.ClaimUntil).Scan(&active); err != nil {
				return err
			}
			if !active {
				return ErrConflict
			}
		}
		if proof := receipt.NativeReclaim; proof != nil {
			original, err := readOperation(ctx, tx, scope, id, current.Plan.Resource)
			if err != nil {
				return err
			}
			if err := recordNativeReclaimObservation(ctx, tx, actor, id, original, *proof, time.Now()); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(receipt)
		if err != nil {
			return err
		}
		result, err = scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations SET status=$5,receipt=$6::jsonb,
			observe_after=CASE WHEN $7 OR $8 THEN clock_timestamp()+interval '15 seconds' ELSE observe_after END,
			claim_until=CASE WHEN $8 THEN LEAST(claim_until,clock_timestamp()) ELSE claim_until END`+
			operationKey+` RETURNING `+operationFields, scope.Tenant, scope.Project, id, key, receipt.Status, string(raw), guarded, lnmpPending))
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, id, result.ID, "local_operation_"+receipt.Status)
	})
	return result, err
}

func (s Store) withAgent(ctx context.Context, token string, scope identity.Scope, id string, apply func(*sql.Tx, identity.Scope) error) error {
	if token == "" {
		return identity.ErrUnauthenticated
	}
	return dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, identity.View)
		if err != nil {
			return err
		}
		member, err := identity.NewStore(tx).AuthorizeProject(ctx, actor, identity.View)
		if err != nil {
			return err
		}
		if member.Role != "viewer" {
			return identity.ErrForbidden
		}
		bound, err := readConnector(ctx, tx, scope, id)
		if errors.Is(err, ErrMissing) || err == nil && (bound.Agent != actor.Principal || bound.Status == "revoked") {
			return identity.ErrForbidden
		}
		if err != nil {
			return err
		}
		return apply(tx, actor)
	})
}

func workDeadline(op Operation) (time.Time, bool) {
	if op.ClaimUntil == nil {
		return time.Time{}, false
	}
	return op.ClaimUntil.Add(-15 * time.Second), true
}
