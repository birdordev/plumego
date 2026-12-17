package alertservice

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func RunController(ctx context.Context, db *sql.DB) error {
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var ready bool
	required := []string{alerts.KubernetesNodeAlertsMigration, alerts.InventoryResolutionMigration,
		alerts.KubernetesNodeConditionsMigration, alerts.BareMetalStorageHealthMigration, alerts.BareMetalChassisHealthMigration, alerts.MaintenanceMigration,
		alerts.KubernetesRolloutAlertsMigration, alerts.KubernetesJobAlertsMigration, inventory.KubernetesJobFailureObservationsMigration,
		alerts.BareMetalTemperatureHealthMigration, inventory.BucketReplicationMigration, inventory.BucketLifecycleMigration,
		inventory.BucketRetentionMigration, alerts.BucketDataProtectionAlertsMigration, alerts.BareMetalMemoryHealthMigration, alerts.BareMetalProcessorHealthMigration,
		podmonitor.AlertsMigration, podmonitor.ThresholdMigration, localruntime.ContainerAlertsMigration, localruntime.ContainerdAlertsMigration, localruntime.ContainerThresholdMigration, localruntime.WebsiteTrafficAlertsMigration, localruntime.WorkspacesMigration, localruntime.WorkspaceEditsMigration, localruntime.WorkspaceRecycleMigration, localruntime.WorkspaceUploadsMigration, localruntime.WorkspaceStreamUploadMigration, localruntime.WorkspaceCopyMigration, localruntime.WorkspaceMoveMigration, localruntime.WorkspaceArchiveMigration, localruntime.WorkspaceTarGzipMigration, localruntime.PodmanPreflightMigration, localruntime.DockerResourcePreflightMigration, localruntime.RetirementPreflightMigration, localruntime.NativeLNMPPreflightMigration, localruntime.ComposeCatalogMigration, localruntime.FirewallPreflightMigration, localruntime.ProjectReleasePreflightMigration, localruntime.ProjectDiagnosticsMigration, localruntime.PostgresCatalogMigration, localruntime.PostgresAccessCatalogMigration, localruntime.PostgresAccessDetailsMigration, localruntime.ProjectRuntimePreflightMigration, localruntime.NativeLNMPPackagePreflightMigration, localruntime.NativeLNMPDatabasePreflightMigration, localruntime.NativeLNMPProvisionPreflightMigration, localruntime.CertificatePreflightMigration, localruntime.CertificateACMEPreflightMigration, localruntime.PVCRecoveryPreflightMigration, localruntime.PITRPreflightMigration, localruntime.ClickHousePreflightMigration, localruntime.CacheAOFPreflightMigration, localruntime.SiteRecoveryPreflightMigration, localruntime.FirewallScanAlertsMigration, localruntime.IntegrityAlertsMigration, localruntime.DiagnosticTimelineMigration, localruntime.WebsiteTrafficDiagnosticsMigration, localruntime.ContainerLifecyclePreflightMigration, localruntime.WebsiteCertificatesMigration, localruntime.HostThresholdAlertsMigration, localruntime.HostDetailThresholdAlertsMigration, localruntime.HostPressureThresholdAlertsMigration, localruntime.HostIOThresholdAlertsMigration, localruntime.ProtectionScheduleAlertsMigration, localruntime.MySQLArchiveAlertsMigration, localruntime.PostgresWALAlertsMigration, localruntime.MonitorFreshnessAlertsMigration, localruntime.WorkloadSourceAlertsMigration, localruntime.WebsiteTrafficSourceHealthMigration, localruntime.WebsiteTrafficDailyMigration, localruntime.WebsiteGatewayRulesMigration, localruntime.FirewallScanCorrelationMigration, localruntime.FirewallCorrelationAlertsMigration, localruntime.SiteMalwareAlertsMigration, localruntime.GatewayReleasePreflightMigration, localruntime.CertificateSelfSignedPreflightMigration}
	required = append(required, localruntime.ProtectionInterruptedAlertsMigration, localruntime.HostServiceRestartAlertsMigration, localruntime.HostServiceRestartEvidenceMigration, localruntime.ProtectionQuotaAlertsMigration, localruntime.RecoveryAlertsMigration, localruntime.PodmanContainerMonitorMigration, localruntime.RecoveryOverdueMigration, localruntime.RepositoryAlertsMigration)
	err := db.QueryRowContext(check, `SELECT count(*)=cardinality($1::text[]) FROM cmp_migrations WHERE version=ANY($1::text[])`, required).Scan(&ready)
	if err != nil || !ready {
		return errors.New("project alert storage migration required")
	}
	return alerts.NewStore(db).WithProjectEvaluation(EvaluateProjectAlerts).Run(ctx)
}

func EvaluateProjectAlerts(ctx context.Context, tx *sql.Tx, tenant, project string) error {
	if err := operations.ExpireProjectApprovals(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := billing.EvaluateProjectBudgetAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateBucketProtectionAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateDatabaseProtectionAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateCacheProtectionAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateTagPolicyAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateInstancePowerAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateBareMetalHealthAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateKubernetesNodeAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := inventory.EvaluateKubernetesWorkloadAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := podmonitor.EvaluateAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := podmonitor.EvaluateThresholdAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateContainerAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateContainerThresholdAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateWorkloadSourceAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateMonitorFreshnessAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateHostThresholdAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneWebsiteTrafficDays(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateRecoveryAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateProtectionScheduleAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateMySQLArchiveAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluatePostgresWALAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateWebsiteTrafficSourceAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateWebsiteTrafficAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateWebsiteCertificateAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateSiteIntegrityAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateFirewallScanAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateFirewallCorrelationAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.EvaluateSiteMalwareAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneNativeLNMPPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneComposeCatalogPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneGatewayReleasePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneFirewallPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneNativeLNMPProvisionPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneNativeLNMPDatabasePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneNativeLNMPPackagePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneProjectRuntimePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneContainerLifecyclePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneProjectReleasePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneCertificatePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneCertificateSelfSignedPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneCertificateACMEPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PrunePVCRecoveryPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneClickHousePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneCacheAOFPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneSiteRecoveryPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PrunePITRPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneRetirementPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PrunePodmanPreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneDockerResourcePreflights(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneDiagnosticObservations(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneWorkspaceReads(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneProjectLogs(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneDatabaseCatalog(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneWorkspaceEdits(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := localruntime.PruneWorkspaceUploads(ctx, tx, tenant, project); err != nil {
		return err
	}
	if err := alerts.EvaluateOperationQueueAlerts(ctx, tx, tenant, project); err != nil {
		return err
	}
	return alerts.ReleaseDeferred(ctx, tx, tenant, project)
}
