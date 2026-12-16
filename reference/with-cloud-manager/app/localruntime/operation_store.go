package localruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	dbutil "github.com/birdordev/plumego/store/db"

	"with-cloud-manager/internal/identity"
)

const operationFields = `operation_id,plan,requester,COALESCE(approver,''),status,created_at,approved_until,claim_until,dispatch_at,run_until,receipt`
const operationScope = scopeCondition + ` AND connector_id=$3`
const operationKey = operationScope + ` AND operation_id=$4`

func scanOperation(row interface{ Scan(...any) error }) (Operation, error) {
	var op Operation
	var plan, receipt []byte
	if err := row.Scan(&op.ID, &plan, &op.Requester, &op.Approver, &op.Status, &op.CreatedAt,
		&op.ApprovedUntil, &op.ClaimUntil, &op.WriteAuthorizedAt, &op.RunUntil, &receipt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Operation{}, ErrMissing
		}
		return Operation{}, err
	}
	if err := json.Unmarshal(plan, &op.Plan); err != nil {
		return Operation{}, err
	}
	if receipt != nil {
		if err := json.Unmarshal(receipt, &op.Receipt); err != nil {
			return Operation{}, err
		}
	}
	return op, nil
}

func (s Store) SubmitOperation(ctx context.Context, token string, scope identity.Scope, id string, input OperationInput) (Operation, error) {
	if !validLabel.MatchString(input.ID) || !input.Plan.valid() || input.Plan.Kind == nativeLNMPPackageKind || input.Plan.Kind == nativeLNMPDatabaseKind || input.Plan.Kind == nativeLNMPProvisionKind || input.Plan.Kind == nativeReclaimCancelKind || input.Plan.workspaceWrite() || input.Plan.retirementCatalogBound() || input.Plan.composeCatalogBound() || input.Plan.gatewayReleaseBound() || input.Plan.firewallBound() || input.Plan.projectReleaseBound() || input.Plan.runtimeInstallBound() {
		return Operation{}, ErrInvalid
	}
	if input.Plan.Kind == siteQuarantineKind {
		intent, valid := input.Plan.siteQuarantineIntent()
		if !valid || intent.ID != input.ID || intent.Connector != id || intent.Tenant != scope.Tenant || intent.Project != scope.Project {
			return Operation{}, ErrInvalid
		}
	}
	if _, browserPlan := input.Plan.nativeLNMPCatalogPlan(); browserPlan {
		return Operation{}, ErrInvalid
	}
	if input.Plan.certificateCatalogBound() {
		return Operation{}, ErrInvalid
	}
	if input.Plan.containerLifecycleCatalogBound() || input.Plan.engineResourceCatalogBound() {
		return Operation{}, ErrInvalid
	}
	if _, browserPlan := input.Plan.pvcRecoveryCatalogTarget(); browserPlan {
		return Operation{}, ErrInvalid
	}
	if _, browserPlan := input.Plan.clickHouseCatalogTarget(); browserPlan {
		return Operation{}, ErrInvalid
	}
	if _, browserPlan := input.Plan.cacheAOFCatalogTarget(); browserPlan {
		return Operation{}, ErrInvalid
	}
	if _, browserPlan := input.Plan.siteRecoveryCatalogTarget(); browserPlan {
		return Operation{}, ErrInvalid
	}
	if _, browserPlan := input.Plan.pitrCatalogTarget(); browserPlan {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		permission := identity.Execute
		if input.Plan.requiresOperationManager() {
			permission = identity.Manage
		}
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, permission)
		if err != nil {
			return err
		}
		connector, err := readConnector(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		if connector.Status == "revoked" {
			return ErrConflict
		}
		if input.Plan.snapshotBound() {
			existing, err := readOperation(ctx, tx, scope, id, input.ID)
			switch {
			case err == nil:
				if existing.Plan != input.Plan || existing.Requester != actor.Principal {
					return ErrConflict
				}
				result = existing
				return nil
			case !errors.Is(err, ErrMissing):
				return err
			}
			if err := checkSnapshotOperationCatalog(ctx, tx, scope, id, input.Plan); err != nil {
				return err
			}
		}
		result, _, err = insertLocalOperation(ctx, tx, actor, id, input)
		return err
	})
	return result, err
}

func insertLocalOperation(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector string, input OperationInput) (Operation, bool, error) {
	raw, err := json.Marshal(input.Plan)
	if err != nil {
		return Operation{}, false, err
	}
	result, err := scanOperation(tx.QueryRowContext(ctx, `INSERT INTO cmp_local_operations
		(tenant_id,project_id,connector_id,operation_id,plan,requester,status)
		VALUES ($1,$2,$3,$4,$5::jsonb,$6,'requested') ON CONFLICT DO NOTHING RETURNING `+operationFields,
		actor.Tenant, actor.Project, connector, input.ID, string(raw), actor.Principal))
	if errors.Is(err, ErrMissing) {
		result, err = readMatchingLocalOperation(ctx, tx, actor, connector, input)
		return result, false, err
	}
	if err != nil {
		return Operation{}, false, err
	}
	return result, true, recordOperation(ctx, tx, actor, connector, result.ID, "local_operation_requested")
}

func readMatchingLocalOperation(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector string, input OperationInput) (Operation, error) {
	result, err := readOperation(ctx, tx, actor, connector, input.ID)
	if err == nil && (result.OperationInput != input || result.Requester != actor.Principal) {
		return Operation{}, ErrConflict
	}
	return result, err
}

func (s Store) ReviewOperation(ctx context.Context, token string, scope identity.Scope, id, key string, review OperationReview) (Operation, error) {
	resumeFiles := review.Action == publishRecoveryFiles
	resumeLNMP := review.Action == resumeNativeLNMPProvision || review.Action == resumeNativeLNMPReload
	approve := review.Action == "approve" || resumeFiles || resumeLNMP
	if !validSHA(review.SHA256) || (!approve && review.Action != "cancel" && review.Action != "abandon") {
		return Operation{}, ErrInvalid
	}
	var result Operation
	err := dbutil.WithTransaction(ctx, s.db, nil, func(tx *sql.Tx) error {
		permission := identity.Manage
		if approve {
			permission = identity.Approve
		}
		actor, err := identity.LockProjectPermission(ctx, tx, token, scope, permission)
		if err != nil {
			return err
		}
		connector, err := readConnector(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		current, err := readOperation(ctx, tx, scope, id, key)
		if err != nil {
			return err
		}
		if current.Plan.SHA256 != review.SHA256 {
			return ErrConflict
		}
		status, event := operationCancelled, "local_operation_cancelled"
		if approve {
			if current.Requester == actor.Principal {
				return identity.ErrForbidden
			}
			if current.Plan.workspaceWrite() {
				if err := checkWorkspaceApproval(ctx, tx, scope, id, current, actor.Principal); err != nil {
					return err
				}
			}
			status, event = operationApproved, "local_operation_approved"
		}
		if !resumeFiles && !resumeLNMP && current.Status == status && (status == operationCancelled || current.Approver == actor.Principal) {
			result = current
			return nil
		}
		if status == operationApproved {
			if connector.Status == "revoked" {
				return ErrConflict
			}
			if err := checkRegistryPullPolicy(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if resumeLNMP || resumeFiles {
			if current.continuationMode() != review.Action || current.Status != operationUncertain && current.Status != operationApproved {
				return ErrConflict
			}
			var elapsed bool
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(clock_timestamp() >=
				CASE WHEN status='uncertain' THEN claim_until ELSE approved_until END,false)
				FROM cmp_local_operations`+operationKey, scope.Tenant, scope.Project, id, key).Scan(&elapsed); err != nil {
				return err
			}
			if !elapsed {
				if current.Status == operationApproved && current.Approver == actor.Principal {
					result = current
					return nil
				}
				return ErrConflict
			}
			if review.Action == resumeNativeLNMPReload {
				event = "local_operation_nginx_reload_resume_approved"
			} else if resumeLNMP {
				event = "local_operation_lnmp_provision_resume_approved"
			} else {
				event = "local_operation_recovery_files_approved"
			}
		} else if review.Action == "abandon" {
			var expired bool
			deadline := current.ClaimUntil
			if current.Plan.firewallBound() && current.WriteAuthorizedAt != nil {
				deadline = current.RunUntil
			}
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(clock_timestamp()>=$1,false)`, deadline).Scan(&expired); err != nil {
				return err
			}
			if !expired || current.Status != operationUncertain || current.Requester == actor.Principal {
				return ErrConflict
			}
			event = "local_operation_abandoned"
		} else if current.Status != operationRequested && (status != operationCancelled || current.Status != operationApproved) {
			return ErrConflict
		}
		if status == operationApproved && current.Plan.Kind == workspaceEditKind {
			if err := checkWorkspaceEditReady(ctx, tx, scope, id, current); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.snapshotBound() {
			if err := checkSnapshotOperationCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && (current.Plan.Kind == workspaceRecycleKind || current.Plan.Kind == workspaceCopyKind ||
			current.Plan.Kind == workspaceMoveKind || current.Plan.Kind == workspaceArchiveKind) {
			if err := checkWorkspaceActionReady(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == workspaceUploadKind {
			if err := checkWorkspaceUploadReady(ctx, tx, scope, id, current); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == "site-gateway" &&
			current.Plan.Action == "retire" && current.Plan.Manifest != "" {
			if err := checkGatewayProtectionDeadline(ctx, tx, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.retirementCatalogBound() {
			if err := checkRetirementCatalogCurrent(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.composeCatalogBound() {
			if err := checkComposeCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.gatewayReleaseBound() {
			if err := checkGatewayReleaseCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.firewallBound() {
			if err := checkFirewallCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == nativeReclaimCancelKind {
			if err := checkNativeReclaimCancel(ctx, tx, scope, id, current.Plan, false); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == nativeLNMPProvisionKind {
			if err := checkNativeLNMPProvisionCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == nativeLNMPDatabaseKind {
			if err := checkNativeLNMPDatabaseCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == nativeLNMPPackageKind {
			if err := checkNativeLNMPPackageCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.runtimeInstallBound() {
			if err := checkProjectRuntimeCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.containerLifecycleCatalogBound() {
			if err := checkContainerLifecycleCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.engineResourceCatalogBound() {
			if err := checkEngineResourceCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.projectReleaseBound() {
			if err := checkProjectReleaseCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if manifest, bound := current.Plan.nativeLNMPCatalogPlan(); status == operationApproved && bound {
			if err := checkNativeLNMPCatalog(ctx, tx, scope, id, current.Plan, manifest); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Kind == siteCertificateBindingKind {
			if err := checkCertificateOperationCatalog(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		if target, bound := current.Plan.pvcRecoveryCatalogTarget(); status == operationApproved && bound {
			if err := checkPVCRecoveryCatalog(ctx, tx, scope, id, target); err != nil {
				return err
			}
		}
		if target, bound := current.Plan.clickHouseCatalogTarget(); status == operationApproved && bound {
			if err := checkClickHouseCatalog(ctx, tx, scope, id, target); err != nil {
				return err
			}
		}
		if target, bound := current.Plan.cacheAOFCatalogTarget(); status == operationApproved && bound {
			if err := checkCacheAOFCatalog(ctx, tx, scope, id, target); err != nil {
				return err
			}
		}
		if target, bound := current.Plan.siteRecoveryCatalogTarget(); status == operationApproved && bound {
			if err := checkSiteRecoveryCatalog(ctx, tx, scope, id, target); err != nil {
				return err
			}
		}
		if target, bound := current.Plan.pitrCatalogTarget(); status == operationApproved && bound {
			if err := checkPITRCatalog(ctx, tx, scope, id, target); err != nil {
				return err
			}
		}
		if status == operationApproved && current.Plan.Version != "" {
			if err := checkOperationVersion(ctx, tx, scope, id, current.Plan); err != nil {
				return err
			}
		}
		result, err = scanOperation(tx.QueryRowContext(ctx, `UPDATE cmp_local_operations SET status=$5,
			approver=CASE WHEN $5='approved' THEN $6 ELSE approver END,
			approved_until=CASE WHEN $5='approved' THEN clock_timestamp()+interval '15 minutes' ELSE approved_until END,
			lease_hash=CASE WHEN $7 THEN NULL ELSE lease_hash END,
			claim_until=CASE WHEN $7 THEN NULL ELSE claim_until END,
			run_until=CASE WHEN $7 THEN NULL ELSE run_until END,
			observe_after=CASE WHEN $7 THEN NULL ELSE observe_after END`+
			operationKey+` RETURNING `+operationFields, scope.Tenant, scope.Project, id, key, status, actor.Principal, resumeLNMP))
		if err != nil {
			return err
		}
		return recordOperation(ctx, tx, actor, id, result.ID, event)
	})
	return result, err
}

func (s Store) GetOperation(ctx context.Context, token string, scope identity.Scope, id, key string) (Operation, error) {
	var result Operation
	err := s.read(ctx, token, scope, func(tx *sql.Tx, _ identity.Scope) error {
		var err error
		result, err = readOperation(ctx, tx, scope, id, key)
		return err
	})
	return result, err
}

func readOperation(ctx context.Context, tx *sql.Tx, scope identity.Scope, id, key string) (Operation, error) {
	return scanOperation(tx.QueryRowContext(ctx, `SELECT `+operationFields+` FROM cmp_local_operations`+
		operationKey, scope.Tenant, scope.Project, id, key))
}

func recordOperation(ctx context.Context, tx *sql.Tx, actor identity.Scope, connector, id, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO cmp_project_audit
		(tenant_id,project_id,category,action,subject_id,resource_kind,account_id,actor_id,outcome,occurred_at,local_connector_id)
		VALUES ($1,$2,'project_access',$3,$4,'local_operation','',$5,'accepted',clock_timestamp(),$6)`,
		actor.Tenant, actor.Project, action, id, actor.Principal, connector)
	return err
}

func checkOperationVersion(ctx context.Context, tx *sql.Tx, scope identity.Scope, id string, plan OperationPlan) error {
	if err := checkSiteRecoveryProtection(plan); err != nil {
		return err
	}
	if plan.composeCatalogBound() {
		return checkComposeOperationVersion(ctx, tx, scope, id, plan)
	}
	if generation := plan.retirementCatalogGeneration(); generation != "" {
		rows, err := tx.QueryContext(ctx, `SELECT plan->>'manifest' FROM cmp_local_operations`+operationScope+`
			AND plan->>'kind'=$4 AND plan->>'target'=$5 AND plan->>'version'=$6 AND plan->>'action'='retire'
			AND plan->>'manifest' IS NOT NULL AND approver IS NOT NULL`, scope.Tenant, scope.Project, id, plan.Kind, plan.Target, plan.Version)
		if err != nil {
			return err
		}
		return checkRetirementCatalogRows(rows, generation)
	}
	var differs, previouslyDeployed bool
	err := tx.QueryRowContext(ctx, `SELECT
		COALESCE(bool_or(plan->>'artifact_sha256'<>$7),false),
		COALESCE(bool_or(status='succeeded' AND CASE WHEN $4='site-project-release'
			THEN plan->>'action' IN ('deploy','rollback')
			WHEN $4='compose' THEN plan->>'action' IN ('install','start','recreate','rollback')
			ELSE plan->>'action'<>'stop' END),false)
		FROM cmp_local_operations`+operationScope+` AND plan->>'kind'=$4 AND plan->>'target'=$5 AND plan->>'version'=$6
		AND approver IS NOT NULL AND ($4<>'`+siteCertificateBindingKind+`' OR (plan->>'resource',plan->>'action')=($8,$9))`,
		scope.Tenant, scope.Project, id, plan.Kind, plan.Target, plan.Version, plan.ArtifactSHA256, plan.Resource, plan.Action).
		Scan(&differs, &previouslyDeployed)
	if err != nil {
		return err
	}
	if differs || plan.Action == "rollback" && !previouslyDeployed {
		return ErrConflict
	}
	return nil
}
