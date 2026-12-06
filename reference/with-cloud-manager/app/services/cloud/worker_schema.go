package cloud

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

type workerMigrationGroup struct {
	failure  string
	versions []string
}

func workerMigrationGroups(cfg WorkerConfig) []workerMigrationGroup {
	groups := []workerMigrationGroup{
		{"operation worker rotation schema is unavailable", []string{operations.WorkerRotationMigration, operations.AccountCooldownMigration}},
	}
	if cfg.Tenant != "" {
		groups = append(groups, workerMigrationGroup{"tenant worker indexes are unavailable", []string{operations.WorkerTenantMigration}})
	}
	if cfg.Pool != "" && cfg.Pool != "all" {
		groups = append(groups, workerMigrationGroup{"operation worker pool schema is unavailable", []string{operations.WorkerPoolsMigration}})
		if cfg.Tenant == "" {
			groups = append(groups, workerMigrationGroup{"operation worker pool rotation schema is unavailable", []string{operations.WorkerPoolRotationMigration}})
		}
	}
	return append(groups,
		workerMigrationGroup{"operation dispatch budget schema is unavailable", []string{operations.DispatchBudgetMigration}},
		workerMigrationGroup{"operation read budget schema is unavailable", []string{operations.ReadBudgetMigration, dbschema.CloudReadBudgetMigration,
			controller.SiteReadBudgetMigration, operations.RedfishReadBudgetMigration, operations.KubernetesSiteOperationReadBudgetMigration}},
		workerMigrationGroup{"operation dispatch revision schema is unavailable", []string{operations.DispatchRevisionMigration}},
		workerMigrationGroup{"image copy rollout schema is unavailable", []string{operations.RolloutCopyPairsMigration}},
		workerMigrationGroup{"instance operation observation schema is unavailable", []string{
			operations.DeletionObservationMigration, operations.VolumeObservationMigration, operations.RetirementEvidenceMigration,
			operations.DeletionPreservationMigration, operations.TencentRetirementEvidenceMigration, operations.HuaweiDeletionPreservationMigration,
			operations.RecoveryFenceMigration, operations.ConsecutiveEvidenceMigration, inventory.InstancePowerManagementMigration,
			inventory.InstanceManagementCoverageMigration, inventory.AssetManagementMigration, operations.LaunchNetworkPolicyMigration,
			operations.OperationPowerEvidenceMigration, operations.RedfishPowerEvidenceMigration, operations.RedfishPXEEvidenceMigration,
			operations.InstanceResizeEvidenceMigration, operations.InstanceResizeAuditMigration, operations.InstanceResizeAlibabaTokenMigration,
			operations.InstanceResizeHuaweiTraceMigration,
		}},
		workerMigrationGroup{"classic load balancer operation schema is unavailable", []string{
			operations.AlibabaClassicListenerRenameMigration, operations.AlibabaClassicTargetGroupRenameMigration,
			operations.AlibabaClassicBackendWeightMigration, operations.AlibabaClassicBackendDetachMigration, operations.AlibabaClassicBackendAttachMigration,
		}},
		workerMigrationGroup{"IPv6 security group rule schema is unavailable", []string{operations.SecurityRuleIPv6Migration}},
		workerMigrationGroup{"DNS record type operation schema is unavailable", []string{operations.DNSCNAMEMigration, operations.DNSMXMigration, operations.DNSTXTMigration, operations.DNSCAAMigration}},
		workerMigrationGroup{"workload scaling schema is unavailable", []string{operations.WorkloadHPAPreflightEvidenceMigration, operations.WorkloadScaleZeroMigration}},
		workerMigrationGroup{"bucket versioning preflight evidence schema is unavailable", []string{operations.BucketRetentionPreflightEvidenceMigration, operations.BucketReplicationPreflightEvidenceMigration}},
		workerMigrationGroup{"workload restart schema is unavailable", []string{operations.WorkloadRestartMigration, operations.WorkloadRestartAdmissionMigration}},
		workerMigrationGroup{"CronJob suspension schema is unavailable", []string{operations.CronJobSuspensionMigration}},
		workerMigrationGroup{"load balancer TLS policy schema is unavailable", []string{operations.LoadBalancerTLSPolicyMigration, operations.HuaweiLoadBalancerTLSPolicyMigration, operations.TencentLoadBalancerTLSPolicyMigration}},
		workerMigrationGroup{"workload operation cooldown schema is unavailable", []string{operations.WorkloadOperationCooldownMigration}},
		workerMigrationGroup{"Kubernetes site rollout schema is unavailable", []string{operations.KubernetesSiteRolloutMigration}},
		workerMigrationGroup{"Kubernetes node maintenance schema is unavailable", []string{
			operations.NodeSchedulingMigration, operations.NodeDrainMigration, operations.NodeDrainAdmissionVersionMigration, operations.NodeDrainStorageMigration,
		}},
		workerMigrationGroup{"database backup operation schema is unavailable", []string{
			operations.AlibabaDatabaseBackupMigration, operations.TencentDatabaseBackupMigration, operations.RDSDatabaseBackupEnginesMigration,
			operations.DatabaseRecoveryBackupsMigration, operations.HuaweiDatabaseRecoveryEnginesMigration,
			operations.TencentPostgresRecoveryMigration, operations.AlibabaPostgresRecoveryMigration, operations.AlibabaSQLServerRecoveryMigration,
			operations.TencentSQLServerRecoveryMigration, operations.TencentSQLServerPointRecoveryMigration, operations.TencentSQLServerSelectedRecoveryMigration,
			operations.TencentSQLServerFileRecoveryMigration, operations.TencentSQLServerRegionalRecoveryMigration,
			operations.TencentSQLServerRegionalPointRecoveryMigration, operations.TencentSQLServerRegionalFileRecoveryMigration,
		}},
	)
}

func checkWorkerSchema(parent context.Context, db *sql.DB, cfg WorkerConfig) error {
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	groups := workerMigrationGroups(cfg)
	var versions []string
	for _, group := range groups {
		versions = append(versions, group.versions...)
	}
	applied, err := readAppliedWorkerMigrations(ctx, db, versions)
	if err != nil {
		return errors.New("operation worker rotation schema is unavailable; run cloud-manager migrate")
	}
	for _, group := range groups {
		for _, version := range group.versions {
			if !applied[version] {
				return errors.New(group.failure + "; run cloud-manager migrate")
			}
		}
	}
	return nil
}

func readAppliedWorkerMigrations(ctx context.Context, db *sql.DB, versions []string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT version FROM cmp_migrations WHERE version = ANY(string_to_array($1, ','))`, strings.Join(versions, ","))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	applied := make(map[string]bool, len(versions))
	for rows.Next() {
		var version string
		if err := rows.Scan(&version); err != nil {
			return nil, err
		}
		applied[version] = true
	}
	return applied, rows.Err()
}
