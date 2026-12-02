package cloud

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
	"with-cloud-manager/internal/provider/publiccloud"
	"with-cloud-manager/internal/provider/redfish"
)

type WorkerConfig struct {
	PowerWitness *PowerReceiptCapture
	Profiles     string
	Mode         string
	Tenant       string
	Pool         string
}

func RunWorker(ctx context.Context, db *sql.DB, cfg WorkerConfig) error {
	store, err := ConfiguredOperationWorkerStore(db, cfg)
	if err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, time.Second)
	var rotationReady, tenantReady, poolReady, budgetReady, readBudgetReady, dispatchRevisionReady, copyPairsReady, instanceObservationReady bool
	var classicLoadBalancerReady, dnsRecordTypesReady bool
	var workloadScaleReady, databaseBackupReady bool
	err = db.QueryRowContext(check, `SELECT
		(SELECT count(*)=2 FROM cmp_migrations WHERE version IN ($1,$2)),
		$5='' OR EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$3),
		$6 IN ('','all') OR EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$4),
		EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$7),
		(SELECT count(*)=2 FROM cmp_migrations WHERE version IN ($8,$9)),
		EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$10),
		EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$11),
		(SELECT count(*)=13 FROM cmp_migrations WHERE version IN ($12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24)),
		(SELECT count(*)=5 FROM cmp_migrations WHERE version IN ($25,$26,$27,$28,$29)),
		(SELECT count(*)=3 FROM cmp_migrations WHERE version IN ($30,$31,$34)),
		(SELECT count(*)=2 FROM cmp_migrations WHERE version IN ($32,$33)),
		(SELECT count(*)=10 FROM cmp_migrations WHERE version IN ($35,$36,$37,$38,$39,$40,$41,$42,$43,$44))`,
		operations.WorkerRotationMigration, operations.AccountCooldownMigration, operations.WorkerTenantMigration, operations.WorkerPoolsMigration,
		cfg.Tenant, cfg.Pool, operations.DispatchBudgetMigration, operations.ReadBudgetMigration, dbschema.CloudReadBudgetMigration,
		operations.DispatchRevisionMigration, operations.RolloutCopyPairsMigration, operations.DeletionObservationMigration, operations.VolumeObservationMigration,
		operations.RetirementEvidenceMigration, operations.DeletionPreservationMigration, operations.TencentRetirementEvidenceMigration,
		operations.HuaweiDeletionPreservationMigration, operations.RecoveryFenceMigration, operations.ConsecutiveEvidenceMigration,
		inventory.InstancePowerManagementMigration, inventory.InstanceManagementCoverageMigration, inventory.AssetManagementMigration,
		operations.LaunchNetworkPolicyMigration, operations.OperationPowerEvidenceMigration, operations.AlibabaClassicListenerRenameMigration,
		operations.AlibabaClassicTargetGroupRenameMigration, operations.AlibabaClassicBackendWeightMigration, operations.AlibabaClassicBackendDetachMigration,
		operations.AlibabaClassicBackendAttachMigration, operations.DNSCNAMEMigration, operations.DNSMXMigration,
		operations.WorkloadHPAPreflightEvidenceMigration, operations.WorkloadScaleZeroMigration, operations.DNSTXTMigration,
		operations.AlibabaDatabaseBackupMigration, operations.TencentDatabaseBackupMigration,
		operations.RDSDatabaseBackupEnginesMigration, operations.DatabaseRecoveryBackupsMigration, operations.HuaweiDatabaseRecoveryEnginesMigration, operations.TencentPostgresRecoveryMigration, operations.AlibabaPostgresRecoveryMigration, operations.AlibabaSQLServerRecoveryMigration, operations.TencentSQLServerRecoveryMigration, operations.TencentSQLServerPointRecoveryMigration, operations.TencentSQLServerSelectedRecoveryMigration, operations.TencentSQLServerFileRecoveryMigration, operations.TencentSQLServerRegionalRecoveryMigration, operations.TencentSQLServerRegionalPointRecoveryMigration, operations.TencentSQLServerRegionalFileRecoveryMigration).
		Scan(&rotationReady, &tenantReady, &poolReady, &budgetReady, &readBudgetReady, &dispatchRevisionReady, &copyPairsReady, &instanceObservationReady,
			&classicLoadBalancerReady, &dnsRecordTypesReady, &workloadScaleReady, &databaseBackupReady)
	cancel()
	if err != nil || !rotationReady {
		return errors.New("operation worker rotation schema is unavailable; run cloud-manager migrate")
	}
	if !tenantReady {
		return errors.New("tenant worker indexes are unavailable; run cloud-manager migrate")
	}
	if !poolReady {
		return errors.New("operation worker pool schema is unavailable; run cloud-manager migrate")
	}
	if !budgetReady {
		return errors.New("operation dispatch budget schema is unavailable; run cloud-manager migrate")
	}
	if !readBudgetReady {
		return errors.New("operation read budget schema is unavailable; run cloud-manager migrate")
	}
	if !dispatchRevisionReady {
		return errors.New("operation dispatch revision schema is unavailable; run cloud-manager migrate")
	}
	if !copyPairsReady {
		return errors.New("image copy rollout schema is unavailable; run cloud-manager migrate")
	}
	if !instanceObservationReady {
		return errors.New("instance operation observation schema is unavailable; run cloud-manager migrate")
	}
	if !classicLoadBalancerReady {
		return errors.New("classic load balancer operation schema is unavailable; run cloud-manager migrate")
	}
	if !dnsRecordTypesReady {
		return errors.New("DNS record type operation schema is unavailable; run cloud-manager migrate")
	}
	if !workloadScaleReady {
		return errors.New("workload scaling schema is unavailable; run cloud-manager migrate")
	}
	if !databaseBackupReady {
		return errors.New("database backup operation schema is unavailable; run cloud-manager migrate")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(cfg.Profiles, &profiles); err != nil {
		return err
	}
	if len(profiles) == 0 {
		return errors.New("worker needs a credential reference map")
	}
	store = store.WithDispatchRevision(models.CurrentBuildRevision()).WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return ConnectPublicCloudOperatorWithReadBudget(ctx, binding, profiles[binding.CredentialRef], nil, beforeRead)
	})
	if err := store.RunWorkerWithWorkloadScale(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
		return ConnectOperator(ctx, binding, profiles[binding.CredentialRef])
	}, func(ctx context.Context, binding identity.CloudAccountBinding, region, cluster string) (provider.WorkloadScaler, error) {
		return connectWorkloadScaler(ctx, binding, profiles[binding.CredentialRef], region, cluster)
	}); err != nil {
		return errors.New("instance operation worker stopped")
	}
	return nil
}

func ConfiguredOperationWorkerStore(db *sql.DB, cfg WorkerConfig) (operations.Store, error) {
	if cfg.Tenant != "" && (!models.ValidRequestSegment(cfg.Tenant) || strings.TrimSpace(cfg.Tenant) != cfg.Tenant) {
		return operations.Store{}, errors.New("CLOUD_MANAGER_WORKER_TENANT must be a tenant ID")
	}
	store, err := operations.NewStore(db).WithTenantRotation().WithWorkerTenant(cfg.Tenant).WithWorkerPool(cfg.Pool)
	if err != nil {
		return operations.Store{}, errors.New("CLOUD_MANAGER_WORKER_POOL must be all, short or long")
	}
	switch cfg.Mode {
	case "", "dispatch":
		if cfg.PowerWitness != nil {
			if cfg.Tenant == "" || cfg.Tenant != cfg.PowerWitness.target.Tenant {
				return operations.Store{}, errors.New("receipt capture requires the approved worker tenant")
			}
			if cfg.Pool == "long" {
				return operations.Store{}, errors.New("receipt capture requires the short or shared worker pool")
			}
			return store.WithPowerOperationObserver(cfg.PowerWitness.target.Operation, cfg.PowerWitness.ObserveOperation)
		}
		return store, nil
	case "observe-only":
		if cfg.PowerWitness != nil {
			return operations.Store{}, errors.New("receipt capture requires a dispatch worker")
		}
		return store.WithObservationOnly(), nil
	default:
		return operations.Store{}, errors.New("CLOUD_MANAGER_WORKER_MODE must be dispatch or observe-only")
	}
}

func ConnectOperator(ctx context.Context, binding identity.CloudAccountBinding, path string) (provider.InstanceOperator, error) {
	switch binding.Provider {
	case awsec2.Name:
		var profile AWSProfile
		if err := LoadPrivateProfile(path, &profile); err != nil {
			return nil, err
		}
		if profile.Ref != binding.CredentialRef {
			return nil, identity.ErrForbidden
		}
		client, err := awsec2.Connect(ctx, profile.Config)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client, nil
	case openstack.Name:
		var profile OpenStackProfile
		if err := LoadPrivateProfile(path, &profile); err != nil {
			return nil, err
		}
		if profile.Ref != binding.CredentialRef {
			return nil, identity.ErrForbidden
		}
		client, err := openstack.Connect(ctx, profile.Config, nil)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client, nil
	case provider.Redfish:
		return connectRedfishPower(ctx, binding, path)
	case provider.TencentCVM, provider.AlibabaECS, provider.HuaweiECS:
		return ConnectPublicCloudOperator(ctx, binding, path, nil)
	default:
		return nil, &provider.Failure{Kind: provider.Unsupported}
	}
}

func ConnectPublicCloudOperator(ctx context.Context, binding identity.CloudAccountBinding, path string, transport http.RoundTripper) (provider.InstanceOperator, error) {
	return ConnectPublicCloudOperatorWithReadBudget(ctx, binding, path, transport, nil)
}

func ConnectPublicCloudOperatorWithReadBudget(ctx context.Context, binding identity.CloudAccountBinding, path string, transport http.RoundTripper,
	beforeRead func(context.Context, bool) error,
) (provider.InstanceOperator, error) {
	var profile PublicCloudProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	if profile.Ref != binding.CredentialRef {
		return nil, identity.ErrForbidden
	}
	client, err := publiccloud.ConnectWithReadBudget(ctx, binding.Provider, profile.Config, transport, beforeRead)
	if provider.IsFailure(err, provider.Unauthorized) {
		return nil, identity.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	if client.Identity() != binding.RemoteIdentity {
		return nil, identity.ErrForbidden
	}
	return client.InstanceOperator(), nil
}

func connectRedfishPower(ctx context.Context, binding identity.CloudAccountBinding, path string) (provider.InstanceOperator, error) {
	var profile RedfishProfile
	if err := LoadPrivateProfile(path, &profile); err != nil {
		return nil, err
	}
	if profile.Ref != binding.CredentialRef || binding.RemoteIdentity != profile.Identity() {
		return nil, identity.ErrForbidden
	}
	client, err := redfish.Connect(ctx, profile.Config, nil)
	if provider.IsFailure(err, provider.Unauthorized) {
		return nil, identity.ErrForbidden
	}
	if err != nil {
		return nil, err
	}
	return redfish.PowerOperator{Client: client}, nil
}
