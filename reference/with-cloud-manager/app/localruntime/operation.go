package localruntime

import (
	"encoding/hex"
	"slices"
	"time"

	"with-cloud-manager/app/delivery"
)

const OperationsMigration = "0377_local_operations"
const OperationLeasesMigration = "0391_local_operation_leases"
const projectReleaseKind = "site-project-release"

const (
	operationRequested = "requested"
	operationApproved  = "approved"
	operationClaimed   = "claimed"
	operationSucceeded = "succeeded"
	operationRejected  = "rejected"
	operationUncertain = "uncertain"
	operationCancelled = "cancelled"
)

func validLocalOperationStatus(status string) bool {
	switch status {
	case operationRequested, operationApproved, operationClaimed, operationSucceeded, operationRejected, operationUncertain, operationCancelled:
		return true
	default:
		return false
	}
}

type OperationPlan struct {
	Manifest       string `json:"manifest,omitempty"`
	Size           int64  `json:"size,omitempty"`
	Generation     string `json:"generation,omitempty"`
	Resource       string `json:"resource,omitempty"`
	Source         string `json:"source,omitempty"`
	BaselineSHA256 string `json:"baseline_sha256,omitempty"`
	Origin         string `json:"origin,omitempty"`
	Kind           string `json:"kind"`
	Target         string `json:"target"`
	Action         string `json:"action"`
	SHA256         string `json:"sha256"`
	Version        string `json:"version,omitempty"`
	ArtifactSHA256 string `json:"artifact_sha256,omitempty"`
}

type OperationInput struct {
	ID   string        `json:"id"`
	Plan OperationPlan `json:"plan"`
}

type Operation struct {
	OperationInput
	Status            string            `json:"status"`
	Requester         string            `json:"requester"`
	Approver          string            `json:"approver,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	ApprovedUntil     *time.Time        `json:"approved_until,omitempty"`
	ClaimUntil        *time.Time        `json:"claim_until,omitempty"`
	WriteAuthorizedAt *time.Time        `json:"write_authorized_at,omitempty"`
	RunUntil          *time.Time        `json:"run_until,omitempty"`
	Receipt           *OperationReceipt `json:"receipt,omitempty"`
}

type OperationWork struct {
	Lease     string     `json:"lease,omitempty"`
	Mode      string     `json:"mode"`
	Operation *Operation `json:"operation,omitempty"`
}

type OperationReview struct {
	SHA256 string `json:"sha256"`
	Action string `json:"action"`
}

type OperationReceipt struct {
	NativeReclaim *delivery.NativeLNMPReclaimObservation `json:"native_lnmp_reclaim,omitempty"`

	SHA256              string                                `json:"sha256"`
	Status              string                                `json:"status"`
	State               string                                `json:"state"`
	Recovery            *delivery.SiteRecoveryDrillReport     `json:"recovery,omitempty"`
	ProjectDataRestore  *delivery.ProjectDataRestoreEvidence  `json:"project_data_restore,omitempty"`
	ProjectDataBackup   *delivery.ProjectDataBackupEvidence   `json:"project_data_backup,omitempty"`
	Runtime             *ProjectRuntimeEvidence               `json:"runtime,omitempty"`
	NativeLNMPProvision *delivery.NativeLNMPProvisionEvidence `json:"native_lnmp_provision,omitempty"`
	NativeLNMPDatabase  *delivery.NativeLNMPDatabaseEvidence  `json:"native_lnmp_database,omitempty"`
	NativeLNMPRelease   *delivery.NativeLNMPReleaseEvidence   `json:"native_lnmp_release,omitempty"`
	Compose             *ComposeDeploymentEvidence            `json:"compose,omitempty"`
	Container           *ContainerLifecycleEvidence           `json:"container,omitempty"`
	PVCRecovery         *delivery.PVCRecoveryReport           `json:"pvc_recovery,omitempty"`
	PostgresPITR        *delivery.PITREvidence                `json:"postgres_pitr,omitempty"`
	MySQLPITR           *delivery.PITREvidence                `json:"mysql_pitr,omitempty"`
	Keeper              *delivery.KeeperEvidence              `json:"clickhouse_keeper,omitempty"`
	CacheAOFRestore     *delivery.CacheAOFRestoreEvidence     `json:"cache_aof_restore,omitempty"`
	ClickHouseRestore   *delivery.ClickHouseRestoreEvidence   `json:"clickhouse_restore,omitempty"`
	CertificateIssued   *delivery.GatewayCertificateBundle    `json:"certificate_issued,omitempty"`
	CertificateACME     *delivery.GatewayACMEEvidence         `json:"certificate_acme,omitempty"`
}

func (r OperationReceipt) same(other OperationReceipt) bool {
	if r.SHA256 != other.SHA256 || r.Status != other.Status || r.State != other.State {
		return false
	}
	if (r.ProjectDataRestore == nil) != (other.ProjectDataRestore == nil) ||
		r.ProjectDataRestore != nil && *r.ProjectDataRestore != *other.ProjectDataRestore {
		return false
	}
	if (r.ProjectDataBackup == nil) != (other.ProjectDataBackup == nil) ||
		r.ProjectDataBackup != nil && *r.ProjectDataBackup != *other.ProjectDataBackup {
		return false
	}
	if (r.Runtime == nil) != (other.Runtime == nil) || r.Runtime != nil && *r.Runtime != *other.Runtime {
		return false
	}
	if (r.NativeReclaim == nil) != (other.NativeReclaim == nil) ||
		r.NativeReclaim != nil && *r.NativeReclaim != *other.NativeReclaim {
		return false
	}
	if (r.NativeLNMPProvision == nil) != (other.NativeLNMPProvision == nil) ||
		r.NativeLNMPProvision != nil && *r.NativeLNMPProvision != *other.NativeLNMPProvision {
		return false
	}
	if (r.NativeLNMPDatabase == nil) != (other.NativeLNMPDatabase == nil) ||
		r.NativeLNMPDatabase != nil && *r.NativeLNMPDatabase != *other.NativeLNMPDatabase {
		return false
	}
	if (r.NativeLNMPRelease == nil) != (other.NativeLNMPRelease == nil) ||
		r.NativeLNMPRelease != nil && *r.NativeLNMPRelease != *other.NativeLNMPRelease {
		return false
	}
	if (r.Compose == nil) != (other.Compose == nil) || r.Compose != nil &&
		(r.Compose.Configuration != other.Compose.Configuration || !slices.Equal(r.Compose.Services, other.Compose.Services) ||
			(r.Compose.Uninstall == nil) != (other.Compose.Uninstall == nil) ||
			r.Compose.Uninstall != nil && !r.Compose.Uninstall.same(*other.Compose.Uninstall)) {
		return false
	}
	if (r.Container == nil) != (other.Container == nil) || r.Container != nil && *r.Container != *other.Container {
		return false
	}
	if (r.PVCRecovery == nil) != (other.PVCRecovery == nil) || r.PVCRecovery != nil && *r.PVCRecovery != *other.PVCRecovery {
		return false
	}
	if (r.PostgresPITR == nil) != (other.PostgresPITR == nil) || r.PostgresPITR != nil && *r.PostgresPITR != *other.PostgresPITR {
		return false
	}
	if (r.MySQLPITR == nil) != (other.MySQLPITR == nil) || r.MySQLPITR != nil && *r.MySQLPITR != *other.MySQLPITR {
		return false
	}
	if (r.Keeper == nil) != (other.Keeper == nil) || r.Keeper != nil && *r.Keeper != *other.Keeper {
		return false
	}
	if (r.ClickHouseRestore == nil) != (other.ClickHouseRestore == nil) || r.ClickHouseRestore != nil && *r.ClickHouseRestore != *other.ClickHouseRestore {
		return false
	}
	if (r.CacheAOFRestore == nil) != (other.CacheAOFRestore == nil) || r.CacheAOFRestore != nil && *r.CacheAOFRestore != *other.CacheAOFRestore {
		return false
	}
	if (r.CertificateIssued == nil) != (other.CertificateIssued == nil) ||
		r.CertificateIssued != nil && *r.CertificateIssued != *other.CertificateIssued {
		return false
	}
	if (r.CertificateACME == nil) != (other.CertificateACME == nil) || r.CertificateACME != nil && *r.CertificateACME != *other.CertificateACME {
		return false
	}
	if r.Recovery == nil || other.Recovery == nil {
		return r.Recovery == other.Recovery
	}
	return *r.Recovery == *other.Recovery
}

func (p OperationPlan) renewable() bool {
	if p.Kind == kiriKind {
		return true
	}
	switch p.Kind {
	case projectReleaseKind:
		return p.projectDataOperation() && p.projectReleaseBound()
	case hostMountKind:
		return p.Action == restoreThinCrossPool
	case "compose":
		return p.composeCatalogBound()
	case dockerResourceKind:
		return p.Action == "pull-image"
	case podmanResourceKind:
		return p.Action == "pull-image" && p.Manifest != ""
	case "site-gateway":
		return p.Action == "retire" && p.Manifest != ""
	case siteCertificateBindingKind:
		return p.Action == "automate"
	case nativeLNMPReleaseKind, "site-postgres-restore", "site-postgres-stream-restore", "site-mysql-restore", SiteRecoveryDrillKind, nativeLNMPDatabaseKind, nativeLNMPProvisionKind, nativeLNMPPackageKind, projectRuntimeInstallKind, pvcRecoveryKind, postgresPITRKind, mysqlPITRKind, keeperApprovalKind, chRestoreKind, cacheAOFRestoreKind:
		return true
	case workspaceUploadKind, workspaceCopyKind, workspaceMoveKind, workspaceRecycleKind:
		return p.Size > delivery.WorkspaceDownloadLimit
	case workspaceArchiveKind:
		return p.Size > 0
	default:
		return false
	}
}

func (p OperationPlan) valid() bool {
	if !validLabel.MatchString(p.Target) || !validSHA(p.SHA256) {
		return false
	}
	if p.Kind == kiriKind {
		return p.validKiri()
	}
	if p.Kind == postgresMembershipKind {
		_, valid := p.postgresMembershipBinding()
		return valid
	}
	if p.Kind == postgresDatabaseACLKind {
		_, valid := p.postgresDatabaseACLBinding()
		return valid
	}
	if p.Kind == mysqlDatabaseACLKind {
		_, valid := p.mysqlACLBinding()
		return valid
	}
	if p.Kind == mysqlDatabaseCreateKind {
		return p.validMySQLDatabaseCreate()
	}
	if p.Kind == postgresRoleKind {
		return p.validPostgresRole()
	}
	if p.hostServiceBound() {
		return p.validHostService()
	}
	if p.Kind == hostProcessKind {
		return p.validHostProcess()
	}
	if p.Kind == hostMountKind {
		return p.validHostMount()
	}
	if p.Kind == siteQuarantineKind {
		_, valid := p.siteQuarantineIntent()
		return valid
	}
	if p.Kind == siteCertificateBindingKind {
		return p.validSiteCertificateBinding()
	}
	if p.Kind == nativeLNMPReleaseKind {
		return p.validNativeLNMPRelease()
	}
	if p.engineResourceCatalogBound() {
		_, valid := p.engineResourceBaseline()
		return valid && validSHA(p.ArtifactSHA256) && validLabel.MatchString(p.Resource)
	}
	if p.Kind == podmanResourceKind {
		kind, _ := engineResourceAction(p.Action)
		return kind != "" && validLabel.MatchString(p.Resource) && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) &&
			p.SHA256 == podmanResourceFingerprint(p.ArtifactSHA256, p.BaselineSHA256, p.Action, p.Resource) &&
			p.Manifest == "" && p.Generation == "" && p.Size == 0 && p.Origin == "" && p.Source == "" && p.Version == ""
	}
	if p.Kind == workspaceArchiveKind {
		return p.Origin == "" && p.Version == "" && p.BaselineSHA256 == "" && p.Source == "" &&
			validSHA(p.Generation) && p.archiveFiles() != nil && p.SHA256 == p.archiveFingerprint()
	}
	if p.Kind == SiteRecoveryDrillKind {
		_, valid := p.recoveryDrillSummary()
		return valid && p.Action == "restore" && validLabel.MatchString(p.Version) &&
			validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && p.Size == 0 &&
			p.Resource == "" && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == pvcRecoveryKind {
		_, valid := p.pvcRecoveryPlan()
		return valid && p.Action == "restore" && p.Version == "" && p.BaselineSHA256 == "" &&
			p.Size == 0 && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == postgresPITRKind {
		_, valid := p.postgresPITRPlan()
		return valid && p.Action == "restore" && p.Version == "" && p.BaselineSHA256 == "" &&
			p.Size == 0 && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == mysqlPITRKind {
		_, valid := p.mysqlPITRPlan()
		return valid && p.Action == "restore" && p.Version == "" && p.BaselineSHA256 == "" &&
			p.Size == 0 && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == keeperApprovalKind {
		_, valid := p.keeperPlan()
		return valid && p.Action == "restore" && p.Version == "" && p.BaselineSHA256 == "" &&
			p.Size == 0 && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == chRestoreKind {
		_, valid := p.chRestorePlan()
		return valid && p.Action == "restore" && p.Version == "" && p.BaselineSHA256 == "" &&
			p.Size == 0 && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == cacheAOFRestoreKind {
		_, valid := p.cacheAOFPlan()
		return valid && p.Action == "restore" && p.Version == "" && p.BaselineSHA256 == "" &&
			p.Size == 0 && p.Generation == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == nativeReclaimCancelKind {
		return p.validNativeReclaimCancel()
	}
	if p.Kind == nativeLNMPProvisionKind {
		_, valid := p.nativeLNMPProvisionPlan()
		return valid
	}
	if p.Kind == nativeLNMPDatabaseKind {
		_, valid := p.nativeLNMPDatabasePlan()
		return valid
	}
	if p.Kind == nativeLNMPPackageKind {
		_, valid := p.nativeLNMPPackagePlan()
		return valid
	}
	if p.Kind == projectRuntimeInstallKind {
		_, valid := p.runtimeInstallPlan()
		return valid && p.Action == "install" && p.BaselineSHA256 == "" && p.Size == 0 &&
			p.Resource == "" && p.Origin == "" && p.Source == ""
	}
	if p.Kind == containerLifecycleKind {
		_, valid := p.containerLifecycleSummary()
		return valid && validLabel.MatchString(p.Resource) &&
			validLabel.MatchString(p.Version) && validSHA(p.BaselineSHA256) && validSHA(p.ArtifactSHA256) &&
			p.SHA256 == p.containerLifecycleFingerprint() && p.Size == 0 && p.Source == "" &&
			(p.Generation == "" || p.Generation == p.ArtifactSHA256) && p.Origin == ""
	}
	if p.Kind == "site-gateway" && p.Action == "retire" && p.Manifest != "" {
		return p.validProtectedGatewayRetirement()
	}
	if p.gatewayReleaseBound() {
		_, valid := p.gatewayReleaseManifest()
		return valid && p.Source == "" && p.Resource == "" && p.Generation == "" && p.Origin == "" && p.Size == 0
	}
	if p.composeCatalogBound() {
		if p.Kind == composeVolumeKind {
			_, valid := p.composeVolumeCatalogManifest()
			return valid && p.Source == "" && p.Generation == "" && p.Origin == "" && p.Size == 0
		}
		_, valid := p.composeCatalogManifest()
		return valid && p.Source == "" && p.Resource == "" && p.Generation == "" && p.Origin == "" && p.Size == 0
	}
	if p.firewallBound() {
		_, valid := p.firewallManifest()
		return valid && p.Source == "" && p.Resource == "" && p.Generation == "" && p.Origin == "" && p.Size == 0
	}
	if p.projectReleaseBound() {
		_, valid := p.projectReleaseManifest()
		return valid && p.Source == "" && p.Resource == "" && p.Generation == "" && p.Origin == "" && p.Size == 0
	}
	if p.Manifest != "" {
		return false
	}
	if p.Kind == workspaceCopyKind || p.Kind == workspaceMoveKind {
		actionMatches := p.Kind == workspaceCopyKind && p.Action == "copy" || p.Kind == workspaceMoveKind && p.Action == "move"
		return actionMatches && p.Source != p.Resource && delivery.ValidWorkspacePath(p.Source) &&
			delivery.ValidWorkspacePath(p.Resource) && validSHA(p.Generation) && validSHA(p.ArtifactSHA256) &&
			p.Size >= 0 && p.Size <= delivery.WorkspaceTransferLimit && p.Origin == "" && p.Version == "" && p.Manifest == "" &&
			p.BaselineSHA256 == "" && p.SHA256 == p.copyFingerprint()
	}
	if p.Source != "" {
		return false
	}
	if p.Kind == workspaceUploadKind {
		return p.Action == "upload" && p.Size >= 0 && p.Size <= delivery.WorkspaceUploadLimit &&
			delivery.ValidWorkspacePath(p.Resource) && validSHA(p.Generation) && validSHA(p.ArtifactSHA256) &&
			p.Version == "" && p.BaselineSHA256 == "" && p.Origin == ""
	}
	if p.Kind == workspaceRecycleKind {
		return (p.Action == "trash" || p.Action == "restore") && delivery.ValidWorkspacePath(p.Resource) &&
			validSHA(p.Generation) && validSHA(p.ArtifactSHA256) && workspaceJobID.MatchString(p.Origin) &&
			p.Size >= 0 && p.Size <= delivery.WorkspaceTransferLimit && p.Version == "" && p.BaselineSHA256 == "" && p.SHA256 == p.recycleFingerprint()
	}
	if p.Size != 0 {
		return false
	}
	if p.Origin != "" {
		return false
	}
	if p.Kind == projectReleaseKind {
		return p.Generation == "" && p.Resource == "" && (p.Action == "deploy" || p.Action == "rollback") &&
			validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	}
	if p.Kind == firewallChangeKind {
		return p.Generation == "" && p.Resource == "" && p.Action == "apply" &&
			validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	}
	if p.Kind == workspaceEditKind {
		return p.Action == "edit" && delivery.ValidWorkspacePath(p.Resource) && p.Resource != "." &&
			validSHA(p.Generation) && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) &&
			p.BaselineSHA256 != p.ArtifactSHA256 && p.Version == ""
	}
	if p.Generation != "" || p.Kind != composeVolumeKind && p.Resource != "" ||
		p.Kind != "kubernetes-release" && p.Kind != composeVolumeKind && p.Kind != "site-gateway" && p.Kind != "site-postgres-restore" && p.Kind != "site-mysql-restore" && p.Kind != "site-postgres-stream-restore" && p.Kind != "kubernetes-install" && p.Kind != "site-systemd" && p.Kind != "site-container" && p.BaselineSHA256 != "" {
		return false
	}
	switch p.Kind {
	case composeVolumeKind:
		return p.Action == composeVolumeRemove && validLabel.MatchString(p.Resource) && validSHA(p.ArtifactSHA256) &&
			validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	case "compose":
		return validSHA(p.ArtifactSHA256) && validLabel.MatchString(p.Version) &&
			(p.Action == "install" || p.Action == "start" || p.Action == "stop" ||
				p.Action == "recreate" || p.Action == "rollback")
	case "kubernetes-install":
		return p.Action == "install" && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	case "site-content":
		return p.Action == "publish" && validSHA(p.ArtifactSHA256) && validLabel.MatchString(p.Version)
	case "site-container":
		_, supported := containerAction(p.Action)
		return supported && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	case "site-systemd":
		return (p.Action == "start" || p.Action == "stop" || p.Action == "restart") && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	case "site-postgres-restore", "site-mysql-restore", "site-postgres-stream-restore":
		return p.Action == "restore" && validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	case "site-gateway":
		return (p.Action == "apply" || p.Action == "adopt" || p.Action == "retire") &&
			validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version)
	case "kubernetes-release":
		return validSHA(p.ArtifactSHA256) && validSHA(p.BaselineSHA256) && validLabel.MatchString(p.Version) &&
			(p.Action == "deploy" || p.Action == "rollback")
	case "colima-profile", "lima-vm":
		return validSHA(p.ArtifactSHA256) && p.Version == "" && (p.Action == "start" || p.Action == "stop")
	default:
		return false
	}
}

func (p OperationPlan) workspaceWrite() bool {
	return p.Kind == workspaceEditKind || p.Kind == workspaceRecycleKind || p.Kind == workspaceUploadKind || p.Kind == workspaceCopyKind || p.Kind == workspaceMoveKind || p.Kind == workspaceArchiveKind
}

func (p OperationPlan) requiresOperationManager() bool {
	if p.Kind == kiriKind {
		return true
	}
	if p.snapshotBound() {
		return true
	}
	return p.gatewayReleaseBound() || p.composeCatalogBound() || p.projectReleaseBound() || p.Kind == siteCertificateBindingKind || p.Kind == nativeLNMPReleaseKind || p.Kind == "site-gateway" && p.Action == "retire" && p.Manifest != "" ||
		p.workspaceWrite() || p.Kind == siteQuarantineKind || p.Kind == firewallChangeKind || p.Kind == podmanResourceKind || p.Kind == dockerResourceKind || p.Kind == SiteRecoveryDrillKind ||
		p.Kind == projectRuntimeInstallKind || p.Kind == nativeLNMPPackageKind || p.Kind == nativeLNMPDatabaseKind || p.Kind == nativeLNMPProvisionKind || p.Kind == nativeReclaimCancelKind || p.Kind == containerLifecycleKind || p.Kind == pvcRecoveryKind || p.Kind == postgresPITRKind || p.Kind == mysqlPITRKind || p.Kind == keeperApprovalKind || p.Kind == chRestoreKind || p.Kind == cacheAOFRestoreKind
}

func validSHA(value string) bool {
	if len(value) != 64 {
		return false
	}
	raw, err := hex.DecodeString(value)
	return err == nil && hex.EncodeToString(raw) == value
}

func (p OperationPlan) matchesState(state string) bool {
	if p.Kind == kiriKind {
		return state != "" && state == kiriState(p.Action)
	}
	if p.Kind == mysqlDatabaseACLKind {
		return p.Action == mysqlDatabaseACLGrant && state == "database_privilege_granted" ||
			p.Action == mysqlDatabaseACLRevoke && state == "database_privilege_revoked"
	}
	if p.Kind == mysqlDatabaseCreateKind {
		return state == mysqlDatabaseCreated
	}
	if p.Kind == postgresDatabaseACLKind {
		return p.Action == postgresDatabaseACLGrant && state == "database_privilege_granted" ||
			p.Action == postgresDatabaseACLRevoke && state == "database_privilege_revoked"
	}
	if p.Kind == postgresMembershipKind {
		return p.Action == postgresMembershipGrant && state == "membership_granted" ||
			p.Action == postgresMembershipRevoke && state == "membership_revoked"
	}
	if p.Kind == postgresRoleKind {
		return state == postgresRoleCreated
	}
	if p.Kind == projectReleaseKind && p.Action == delivery.ProjectDataBackup {
		return state == "data_backed_up"
	}
	if p.Kind == projectReleaseKind && p.Action == delivery.ProjectDataSeed {
		return state == projectDataSeeded
	}
	if p.Kind == projectReleaseKind && p.Action == delivery.ProjectDataRestore {
		return state == projectDataRestored
	}
	if p.Kind == projectReleaseKind && p.Action == delivery.ProjectDataReclaim {
		return state == "data_reclaimed"
	}
	if p.Kind == projectReleaseKind && p.Action == delivery.ProjectReclaim {
		return state == "reclaimed"
	}
	if p.Kind == projectReleaseKind && p.Action == delivery.ProjectRetire {
		return state == "retired"
	}
	if p.Kind == projectReleaseKind && p.Action == projectRegistrationAction {
		return state == "registered"
	}
	if p.Kind == hostProcessKind {
		return state == processTerminated
	}
	if p.Kind == hostMountKind {
		return p.Action == "mount" && state == volumeMounted || p.Action == "unmount" && state == volumeUnmounted ||
			p.Action == enableMountBoot && state == mountBootEnabled || p.Action == disableMountBoot && state == mountBootDisabled ||
			p.Action == retireThinPool && state == thinPoolRetired ||
			p.Action == createThinPool && state == thinPoolCreated ||
			p.Action == growThinPool && state == thinPoolGrown ||
			p.Action == createThinVolume && state == thinVolumeCreated ||
			p.Action == createThinSnapshot && state == thinSnapshotCreated ||
			p.Action == restoreThinSnapshot && state == thinSnapshotRestored ||
			p.Action == restoreThinCrossPool && state == thinCrossPoolRestored ||
			p.Action == retireThinSnapshot && state == thinSnapshotRetired ||
			p.Action == createVolumeGroup && state == volumeGroupCreated || p.Action == retireVolumeGroup && state == volumeGroupRetired ||
			p.Action == growMount && state == volumeGrown || p.Action == growLogicalVolume && state == logicalVolumeGrown ||
			p.Action == growPhysicalVolume && state == physicalVolumeGrown ||
			p.Action == initializePhysicalVolume && state == physicalVolumeInitialized ||
			p.Action == attachPhysicalVolume && state == physicalVolumeAttached || p.Action == detachPhysicalVolume && state == physicalVolumeDetached || (p.Action == growPartition || p.Action == growPartitionOnline) && state == partitionGrown ||
			p.Action == refreshPartitionCapacity && state == partitionRefreshed
	}
	if (p.hostServiceBound() || p.projectReleaseBound()) && delivery.ServiceStartupAction(p.Action) {
		return p.Action == delivery.ServiceEnableAtBoot && state == delivery.ServiceBootEnabled ||
			p.Action == delivery.ServiceDisableAtBoot && state == delivery.ServiceBootDisabled
	}
	if p.Kind == siteQuarantineKind {
		return state == "isolated"
	}
	if p.Kind == siteCertificateBindingKind {
		return p.Action == "bind" && state == "bound" || p.Action == "automate" && state == "acme_managed" || p.Action == "generate" && state == "generated"
	}
	if p.Kind == nativeLNMPReleaseKind {
		return state == "active"
	}
	if p.Kind == containerLifecycleKind {
		if control, ok := containerAction(p.Action); ok {
			return state == control.receiptState()
		}
		return p.Action == "create" && state == "created" || p.Action == "retire" && state == "retired"
	}
	if p.Kind == nativeReclaimCancelKind {
		return state == nativeReclaimCancelled
	}
	if p.Kind == nativeLNMPProvisionKind {
		return state == "active"
	}
	if p.Kind == nativeLNMPDatabaseKind {
		return state == "initialized"
	}
	if p.Kind == projectRuntimeInstallKind || p.Kind == nativeLNMPPackageKind {
		return state == "installed"
	}
	if p.Kind == SiteRecoveryDrillKind || p.Kind == pvcRecoveryKind || p.Kind == postgresPITRKind || p.Kind == mysqlPITRKind || p.Kind == keeperApprovalKind || p.Kind == chRestoreKind || p.Kind == cacheAOFRestoreKind {
		return state == "restored"
	}
	if p.Kind == podmanResourceKind || p.Kind == dockerResourceKind {
		kind, creating := engineResourceAction(p.Action)
		return kind != "" && (creating && state == "present" || !creating && state == "absent")
	}
	if p.Kind == firewallChangeKind {
		return p.firewallBound() && state == firewallConfirmed || !p.firewallBound() && state == firewallGuarded
	}
	if p.Kind == workspaceCopyKind {
		return state == "copied"
	}
	if p.Kind == workspaceMoveKind {
		return state == "moved"
	}
	if p.Kind == workspaceArchiveKind {
		return p.Action == "archive" && state == "archived" || p.Action == "extract" && state == "extracted"
	}
	if p.Kind == workspaceUploadKind {
		return state == "uploaded"
	}
	if p.Kind == "site-container" && p.Action == "pause" {
		return state == "paused"
	}
	if p.Kind == workspaceEditKind {
		return state == "edited"
	}
	if p.Kind == workspaceRecycleKind {
		return p.Action == "trash" && state == "trashed" || p.Action == "restore" && state == "restored"
	}
	if p.Kind == "site-content" {
		return state == "published"
	}
	if p.Kind == "site-gateway" && p.Action == "retire" {
		return state == "retired"
	}
	if p.Kind == "site-postgres-restore" || p.Kind == "site-mysql-restore" || p.Kind == "site-postgres-stream-restore" {
		return state == "restored"
	}
	if p.Action == composeVolumeRemove {
		return state == "absent"
	}
	if p.Kind == "compose" && p.Action == composeUninstallAction {
		return state == composeUninstalled
	}
	if p.Action == "stop" {
		return state == "stopped"
	}
	return state == "running"
}

func (p OperationPlan) acceptsReceipt(receipt OperationReceipt) bool {
	if receipt.SHA256 != p.SHA256 || !p.acceptsComposeEvidence(receipt) || !p.acceptsProjectDataBackupEvidence(receipt) ||
		!p.acceptsProjectDataRestoreEvidence(receipt) || !p.acceptsNativeLNMPReleaseEvidence(receipt) || !p.acceptsNativeLNMPDatabaseEvidence(receipt) ||
		(receipt.NativeLNMPProvision != nil) != (p.Kind == nativeLNMPProvisionKind && receipt.Status == operationSucceeded) ||
		(receipt.NativeReclaim != nil) != (p.Kind == nativeReclaimCancelKind && receipt.Status == operationSucceeded) {
		return false
	}
	if p.Kind == SiteRecoveryDrillKind && receipt.Recovery == nil &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed) {
		summary, valid := p.recoveryDrillSummary()
		if !valid || summary.Mode == delivery.NativeRecoveryDrillMode {
			return false
		}
	}
	if (receipt.CertificateIssued != nil) != (p.Kind == siteCertificateBindingKind && p.Action == "generate" && receipt.Status == operationSucceeded) ||
		receipt.CertificateIssued != nil && !p.acceptsSelfSignedEvidence(receipt.CertificateIssued) {
		return false
	}
	if (receipt.CertificateACME != nil) != (p.Kind == siteCertificateBindingKind && p.Action == "automate" && receipt.Status == operationSucceeded) ||
		receipt.CertificateACME != nil && !receipt.CertificateACME.Valid() {
		return false
	}
	if (receipt.PVCRecovery != nil) != (p.Kind == pvcRecoveryKind &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)) {
		return false
	}
	if (receipt.PostgresPITR != nil) != (p.Kind == postgresPITRKind &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)) {
		return false
	}
	if (receipt.MySQLPITR != nil) != (p.Kind == mysqlPITRKind &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)) {
		return false
	}
	if (receipt.Keeper != nil) != (p.Kind == keeperApprovalKind &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)) {
		return false
	}
	if (receipt.ClickHouseRestore != nil) != (p.Kind == chRestoreKind &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)) {
		return false
	}
	if (receipt.CacheAOFRestore != nil) != (p.Kind == cacheAOFRestoreKind &&
		(receipt.Status == operationSucceeded || receipt.State == recoveryObjectivesMissed)) {
		return false
	}
	if (receipt.Runtime != nil) != (p.Kind == projectRuntimeInstallKind && receipt.Status == operationSucceeded) ||
		receipt.Runtime != nil && (!validSHA(receipt.Runtime.RuntimeSHA256) || !validSHA(receipt.Runtime.TreeSHA256)) {
		return false
	}
	if (receipt.Container != nil) != (p.Kind == containerLifecycleKind && receipt.Status == operationSucceeded) {
		return false
	}
	if receipt.Container != nil {
		summary, valid := p.containerLifecycleSummary()
		if !valid || !validSHA(receipt.Container.ContainerID) || p.Action != "create" && summary.ContainerID != receipt.Container.ContainerID {
			return false
		}
	}
	switch receipt.Status {
	case operationSucceeded:
		return p.matchesState(receipt.State)
	case operationRejected:
		return receipt.State == "precondition_failed" || p.rejectionObserved(receipt.State)
	case operationUncertain:
		return receipt.State == "unverified" || p.firewallBound() && receipt.State == firewallGuarded ||
			receipt.State == recoveryFilesPending && p.acceptsRecoveryFilesPending() || p.nativeLNMPProvisionPending(receipt.State) || p.nativeReloadPending(receipt.State)
	default:
		return false
	}
}

func (p OperationPlan) rollbackObserved(state string) bool {
	if p.Kind == nativeLNMPReleaseKind && (state == delivery.NativeLNMPInstallAbsent || state == delivery.NativeLNMPPreviousActive) {
		return true
	}
	if p.Kind == projectReleaseKind && (delivery.ProjectServiceAction(p.Action) || p.Action == projectRegistrationAction || p.Action == delivery.ProjectRetire || p.Action == delivery.ProjectReclaim || p.projectDataOperation()) {
		return false
	}
	return (p.Kind == projectReleaseKind || p.Kind == nativeLNMPReleaseKind || p.Kind == siteCertificateBindingKind) && state == "rolled_back" || p.Kind == firewallChangeKind && state == "firewall_reverted"
}

func (p OperationPlan) rejectionObserved(state string) bool {
	if state == gatewayReleaseReverted {
		return p.gatewayProjectCutoverBound()
	}
	if p.Kind == projectReleaseKind && (p.Action == delivery.ProjectDataReclaim && state == projectDataReclaimNotStarted ||
		p.Action == delivery.ProjectDataRestore && (state == projectDataRestoreNotPublished || state == recoveryObjectivesMissed) ||
		p.Action == delivery.ProjectDataSeed && state == projectDataSeedNotPublished) {
		return true
	}
	if p.hostServiceBound() && state == serviceNotDispatched {
		return true
	}
	if p.Kind == hostProcessKind && state == processNotSent {
		return true
	}
	if p.Kind == hostMountKind && state == mountNotSent {
		return true
	}
	if state == composeImagePreparationFailed {
		manifest, ok := p.composeCatalogManifest()
		return ok && len(manifest.PullImages) != 0
	}
	return p.rollbackObserved(state) || p.gatewayReleaseBound() && state == gatewayReleaseNotDispatched || p.Kind == siteQuarantineKind && state == quarantineNotDispatched || p.firewallBound() && state == firewallNotDispatched || p.Kind == SiteRecoveryDrillKind && state == recoveryObjectivesMissed ||
		p.composeCatalogBound() && (state == composeDeploymentFailed || state == composeVersionMismatch) && (p.Action == "install" || p.Action == "recreate" || p.Action == "rollback") ||
		p.Kind == projectRuntimeInstallKind && state == runtimeInstallNotDispatched ||
		p.Kind == nativeLNMPPackageKind && state == nativeLNMPPackageNotDispatched ||
		p.Kind == nativeLNMPDatabaseKind && state == nativeLNMPDatabaseNotDispatched ||
		p.Kind == nativeLNMPProvisionKind && state == nativeLNMPProvisionNotDispatched ||
		p.Kind == nativeReclaimCancelKind && (state == nativeReclaimCancelNotDispatched || state == nativeReclaimCancelTooLate) ||
		p.Kind == containerLifecycleKind && state == containerLifecycleNotDispatched ||
		p.Kind == pvcRecoveryKind && (state == pvcRecoveryNotDispatched || state == recoveryObjectivesMissed) ||
		p.Kind == postgresPITRKind && (state == postgresPITRNotDispatched || state == recoveryObjectivesMissed) ||
		p.Kind == mysqlPITRKind && (state == mysqlPITRNotDispatched || state == recoveryObjectivesMissed) ||
		p.Kind == keeperApprovalKind && (state == keeperNotDispatched || state == recoveryObjectivesMissed) ||
		p.Kind == chRestoreKind && (state == chRestoreNotDispatched || state == recoveryObjectivesMissed) ||
		p.Kind == cacheAOFRestoreKind && (state == cacheAOFNotDispatched || state == recoveryObjectivesMissed)
}
