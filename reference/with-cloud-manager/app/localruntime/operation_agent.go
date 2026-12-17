package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
)

type operationGate func(context.Context) error

func (g operationGate) allowed(ctx context.Context) bool {
	return g == nil || g(ctx) == nil
}

func (a agent) runOperationQueue(ctx context.Context, reportFailure func(string, string, string) error) error {
	limit := 1
	if a.config.OperationWorkers != 0 {
		limit = 20
	}
	for range limit {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := a.token()
		if err != nil {
			return err
		}
		completed, err := a.runOperation(ctx, token, reportFailure)
		if err != nil || !completed {
			return err
		}
	}
	return nil
}

func (a agent) runOperation(ctx context.Context, token string, reportFailure func(string, string, string) error) (bool, error) {
	var response bytes.Buffer
	claim := a.target.JoinPath("operation-claim")
	if a.config.OperationWorkers != 0 {
		claim.RawQuery = "mode=target"
	}
	if err := projecthttp.Run(ctx, projecthttp.Request{
		Target: claim, Method: http.MethodPost, Status: http.StatusOK,
	}, token, nil, &response, a.transport); err != nil {
		return false, err
	}
	var work OperationWork
	if json.Unmarshal(response.Bytes(), &work) != nil {
		return false, errObservation
	}
	if work.Mode == "idle" && work.Operation == nil {
		return false, nil
	}
	op := work.Operation
	filesOnly := work.Mode == publishRecoveryFiles
	resumeLNMP := work.Mode == resumeNativeLNMPProvision || work.Mode == resumeNativeLNMPReload
	if op == nil || !validLabel.MatchString(op.ID) || !op.Plan.valid() ||
		(work.Mode == "execute" && op.nativeReloadInterrupted()) ||
		(work.Mode != "execute" && work.Mode != "observe" && !filesOnly && !resumeLNMP) ||
		((filesOnly || resumeLNMP) && (work.Mode != op.continuationMode() || len(work.Lease) != 26)) ||
		(resumeLNMP && a.journal == nil) ||
		(a.config.OperationWorkers != 0 && len(work.Lease) != 26) {
		return false, errObservation
	}
	execute := work.Mode == "execute" || filesOnly || resumeLNMP
	deadline, valid := workDeadline(*op)
	if execute && (!valid || !time.Now().Before(deadline) || op.Status != operationClaimed) {
		return false, errObservation
	}
	if resumeLNMP {
		if err := a.journal.verify(a.journalScope, *op); err != nil {
			return false, err
		}
	} else if execute && !filesOnly {
		reserved, err := a.journal.reserve(a.journalScope, *op)
		if err != nil {
			return false, err
		}
		execute = reserved
	}

	input := operationLeaseInput{SHA256: op.Plan.SHA256, Lease: work.Lease}
	if filesOnly || resumeLNMP {
		input.Mode = work.Mode
	}
	workCtx, cancel := a.operationContext(ctx, *op, execute, input)
	authorize := func(call context.Context) error {
		if work.Lease != "" {
			current, err := a.token()
			if err != nil {
				return err
			}
			return a.callOperationLease(call, current, *op, input, "authorize", io.Discard)
		}
		return a.callOperationLease(call, token, *op, input, "authorize", io.Discard)
	}
	var state string
	var dispatched bool
	var recovery *delivery.SiteRecoveryDrillReport
	var runtimeEvidence *ProjectRuntimeEvidence
	var projectDataBackup *delivery.ProjectDataBackupEvidence
	var projectDataRestore *delivery.ProjectDataRestoreEvidence
	var composeEvidence *ComposeDeploymentEvidence
	var containerEvidence *ContainerLifecycleEvidence
	var pvcRecovery *delivery.PVCRecoveryReport
	var postgresPITR *delivery.PITREvidence
	var mysqlPITR *delivery.PITREvidence
	var keeper *delivery.KeeperEvidence
	var clickHouseRestore *delivery.ClickHouseRestoreEvidence
	var cacheAOFRestore *delivery.CacheAOFRestoreEvidence
	var certificateIssued *delivery.GatewayCertificateBundle
	var certificateACME *delivery.GatewayACMEEvidence
	var nativeLNMPRelease *delivery.NativeLNMPReleaseEvidence
	var nativeLNMPProvision *delivery.NativeLNMPProvisionEvidence
	var nativeReclaim *delivery.NativeLNMPReclaimObservation
	var nativeLNMPDatabase *delivery.NativeLNMPDatabaseEvidence
	var executionErr error
	switch op.Plan.Kind {
	case workspaceEditKind:
		state, dispatched = a.applyWorkspaceEdit(workCtx, token, *op, execute, input, authorize)
	case workspaceUploadKind:
		state, dispatched, executionErr = a.applyWorkspaceUpload(workCtx, token, *op, execute, input, authorize)
	case workspaceCopyKind, workspaceMoveKind:
		state, dispatched, executionErr = workspaceTransferOperation(workCtx, a.config, *op, execute, authorize)
	case workspaceRecycleKind:
		state, dispatched, executionErr = workspaceRecycleOperation(workCtx, a.config, *op, execute, authorize)
	case SiteRecoveryDrillKind:
		state, dispatched, recovery, executionErr = runSiteRecoveryDrillOperation(workCtx, a.config, *op, execute, filesOnly, authorize)
	case cacheAOFRestoreKind:
		state, dispatched, cacheAOFRestore, executionErr = cacheAOFOperation(workCtx, a.config, *op, execute, authorize)
	case chRestoreKind:
		state, dispatched, clickHouseRestore, executionErr = clickHouseRestoreOperation(workCtx, a.config, *op, execute, authorize)
	case podmanResourceKind:
		state, dispatched, executionErr = a.config.runEngineResourceOperation(workCtx, a.config.PodmanResources, "podman", *op, execute, authorize)
	case dockerResourceKind:
		state, dispatched, executionErr = a.config.runEngineResourceOperation(workCtx, a.config.DockerResources, "docker", *op, execute, authorize)
	case "compose":
		state, dispatched, composeEvidence, executionErr = composeOperation(workCtx, a.config, *op, execute, authorize)
	case composeVolumeKind:
		state, dispatched, executionErr = removeComposeVolumeOperation(workCtx, a.config, *op, execute, authorize)
	case siteQuarantineKind:
		state, dispatched, executionErr = a.siteQuarantineOperation(workCtx, *op, execute, authorize)
	case firewallChangeKind:
		state, dispatched, executionErr = managedFirewallOperation(workCtx, a.config, *op, execute, authorize)
	case projectReleaseKind:
		switch op.Plan.Action {
		case delivery.ProjectDataBackup:
			state, dispatched, projectDataBackup, executionErr = projectDataBackupOperation(workCtx, a.config, *op, execute, authorize)
		case delivery.ProjectDataRestore:
			state, dispatched, projectDataRestore, executionErr = projectDataRestoreOperation(workCtx, a.config, *op, execute, authorize)
		default:
			state, dispatched, executionErr = projectReleaseOperation(workCtx, a.config, *op, execute, authorize)
		}
	case postgresMembershipKind:
		state, dispatched, executionErr = runPostgresMembershipOperation(workCtx, a.config, a.journalScope, *op, execute, authorize)
	case postgresDatabaseACLKind:
		state, dispatched, executionErr = runPostgresDatabaseACLOperation(workCtx, a.config, a.journalScope, *op, execute, authorize)
	case mysqlDatabaseACLKind:
		state, dispatched, executionErr = runMySQLDatabaseACL(workCtx, a.config, *op, execute, authorize)
	case mysqlDatabaseCreateKind:
		state, dispatched, executionErr = runMySQLDatabaseCreate(workCtx, a.config, a.journalScope, *op, execute, authorize)
	case postgresRoleKind:
		state, dispatched, executionErr = runPostgresRoleOperation(workCtx, a.config, a.journalScope, *op, execute, authorize)
	case siteServiceKind:
		state, dispatched, executionErr = siteServiceOperation(workCtx, a.config, *op, execute, authorize)
	case hostProcessKind:
		state, dispatched, executionErr = runHostProcessTermination(workCtx, a.config, *op, execute, authorize)
	case hostMountKind:
		state, dispatched, executionErr = runHostMountOperation(workCtx, a.config, *op, execute, authorize)
	case workspaceArchiveKind:
		state, dispatched, executionErr = workspaceArchiveOperation(workCtx, a.config, *op, execute, authorize)
	case siteCertificateBindingKind:
		switch op.Plan.Action {
		case "automate":
			state, dispatched, certificateACME, executionErr = siteCertificateACMEOperation(workCtx, a.config, *op, execute, authorize)
		case "generate":
			state, dispatched, certificateIssued, executionErr = siteCertificateSelfSignedOperation(workCtx, a.config, a.journalScope, *op, execute, authorize)
		default:
			state, dispatched, executionErr = siteCertificateBindingOperation(workCtx, a.config, *op, execute, authorize)
		}
	case nativeLNMPReleaseKind:
		state, dispatched, nativeLNMPRelease, executionErr = nativeLNMPReleaseOperation(workCtx, a.config, *op, execute, authorize)
	case "site-gateway":
		if op.Plan.gatewayReleaseBound() {
			state, dispatched, executionErr = a.gatewayReleaseOperation(workCtx, *op, execute, authorize)
		} else {
			state, dispatched, executionErr = gatewayOperation(workCtx, a.config, *op, execute, authorize)
		}
	case keeperApprovalKind:
		state, dispatched, keeper, executionErr = keeperApprovalOperation(workCtx, a.config, *op, execute, authorize)
	case mysqlPITRKind:
		state, dispatched, mysqlPITR, executionErr = mysqlPITROperation(workCtx, a.config, *op, execute, authorize)
	case postgresPITRKind:
		state, dispatched, postgresPITR, executionErr = postgresPITROperation(workCtx, a.config, *op, execute, authorize)
	case pvcRecoveryKind:
		state, dispatched, pvcRecovery, executionErr = pvcRecoveryOperation(workCtx, a.config, *op, execute, authorize)
	case "kubernetes-install":
		state, dispatched, executionErr = kubernetesInstallOperation(workCtx, a.config, *op, execute, authorize)
	case nativeReclaimCancelKind:
		state, dispatched, nativeReclaim, executionErr = nativeReclaimCancelOperation(workCtx, a.config, *op, execute, authorize)
	case nativeLNMPProvisionKind:
		state, dispatched, nativeLNMPProvision, executionErr = nativeLNMPProvisionOperation(workCtx, a.config, *op, execute, authorize)
	case nativeLNMPDatabaseKind:
		state, dispatched, nativeLNMPDatabase, executionErr = nativeLNMPDatabaseOperation(workCtx, a.config, *op, execute, authorize)
	case nativeLNMPPackageKind:
		state, dispatched, executionErr = nativeLNMPPackageOperation(workCtx, a.config, *op, execute, authorize)
	case projectRuntimeInstallKind:
		state, dispatched, runtimeEvidence, executionErr = projectRuntimeInstallOperation(workCtx, a.config, *op, execute, authorize)
	case containerLifecycleKind:
		state, dispatched, containerEvidence, executionErr = containerLifecycleOperation(workCtx, a.config, *op, execute, authorize)
	case kiriKind:
		state, dispatched = a.runKiri(workCtx, *op, execute, authorize)
	case "site-container":
		state, dispatched, executionErr = dispatchNativeContainer(workCtx, a.config, *op, execute, authorize)
	default:
		state, dispatched = runLocalOperation(workCtx, a.config, *op, execute, authorize)
	}
	cancel()
	var leaseFailure *delivery.OperationPhaseError
	if errors.As(context.Cause(workCtx), &leaseFailure) && leaseFailure.Phase == "lease_renewal" {
		executionErr = errors.Join(executionErr, leaseFailure)
	}
	var logErr error
	if executionErr != nil {
		logErr = reportFailure(op.ID, op.Plan.Kind, operationFailurePhases(executionErr))
	}
	if filesOnly && recovery == nil {
		return false, logErr
	}
	receipt := OperationReceipt{SHA256: op.Plan.SHA256, Status: operationUncertain, State: "unverified", Recovery: recovery,
		Runtime: runtimeEvidence, ProjectDataBackup: projectDataBackup, ProjectDataRestore: projectDataRestore, Container: containerEvidence, Compose: composeEvidence, PVCRecovery: pvcRecovery, PostgresPITR: postgresPITR, MySQLPITR: mysqlPITR, Keeper: keeper,
		ClickHouseRestore: clickHouseRestore, CacheAOFRestore: cacheAOFRestore, CertificateACME: certificateACME, CertificateIssued: certificateIssued,
		NativeLNMPRelease: nativeLNMPRelease, NativeLNMPDatabase: nativeLNMPDatabase, NativeLNMPProvision: nativeLNMPProvision, NativeReclaim: nativeReclaim}
	switch {
	case op.Plan.matchesState(state):
		receipt.Status, receipt.State = operationSucceeded, state
	case op.Plan.rejectionObserved(state):
		receipt.Status, receipt.State = operationRejected, state
	case op.Plan.firewallBound() && state == firewallGuarded:
		receipt.State = firewallGuarded
	case !execute && op.WriteAuthorizedAt != nil && op.Plan.nativeReloadPending(state):
		receipt.State = state
	case op.Plan.nativeLNMPProvisionPending(state) && (dispatched || (!execute || resumeLNMP) && op.WriteAuthorizedAt != nil):
		receipt.State = state
	case !execute && state == recoveryFilesPending:
		receipt.State = recoveryFilesPending
	case work.Mode == resumeNativeLNMPReload && !dispatched:
		// 授权前状态变化，等待下一次只读核对，不能把部分切换记为已拒绝。
		return false, logErr
	case execute && !dispatched:
		receipt.Status, receipt.State = operationRejected, "precondition_failed"
	}
	if !execute && (op.Plan.Kind == nativeLNMPReleaseKind || op.Plan.firewallBound() || op.Plan.gatewayReleaseBound() || op.Plan.Kind == siteQuarantineKind ||
		op.Plan.snapshotBound() || op.Plan.projectDataOperation() || op.Plan.Kind == SiteRecoveryDrillKind || op.Plan.Kind == nativeReclaimCancelKind) &&
		receipt.State == "unverified" {
		return false, logErr
	}
	if work.Lease != "" {
		current, err := a.token()
		if err != nil {
			return true, errors.Join(err, logErr)
		}
		token = current
	}
	body, err := json.Marshal(operationReceiptInput{OperationReceipt: receipt, Lease: work.Lease})
	if err != nil {
		return true, errors.Join(err, logErr)
	}
	err = projecthttp.Run(ctx, projecthttp.Request{
		Target: a.target.JoinPath("operations", op.ID, "receipt"),
		Method: http.MethodPut, Body: body, Status: http.StatusOK,
	}, token, nil, io.Discard, a.transport)
	return true, errors.Join(err, logErr)
}

func runLocalOperation(ctx context.Context, config collectorConfig, op Operation, execute bool, beforeWrite operationGate) (string, bool) {
	switch op.Plan.Kind {
	case "site-content":
		return siteFileOperation(ctx, config, op, execute, beforeWrite)
	case "site-postgres-restore", "site-mysql-restore", "site-postgres-stream-restore":
		return databaseOperation(ctx, config, op, execute, beforeWrite)
	case "kubernetes-release":
		return kubernetesReleaseOperation(ctx, config, op, execute, beforeWrite)
	case "colima-profile", "lima-vm":
		return vmOperation(ctx, config, op, execute, beforeWrite)
	default:
		return "", false
	}
}
