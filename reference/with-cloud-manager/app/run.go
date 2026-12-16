package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/podmonitor"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/app/services/events"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/kvm"
	"with-cloud-manager/internal/nativeconsole"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/pgstandby"
	"with-cloud-manager/internal/provider"
)

func Run(parent context.Context, args []string) (retErr error) {
	if !ValidCommand(args) {
		return errors.New("usage: cloud-manager " + localruntime.Usage + "|" + localruntime.ComposeUsage + "|" + localruntime.VMUsage + "|" + localruntime.KubernetesReleaseUsage + "|" + commands.HybridCapacityUsage + "|billing COMMAND TENANT PROJECT ACCOUNT PERIOD SOURCE ...|billing-{import,replay,source,allocate,allocation-replay} TENANT PROJECT ACCOUNT PERIOD SOURCE ...|billing-verify-close MANIFEST|billing-verify-project-close MANIFEST|cmdb-migrate|cmdb-sync TENANT PROJECT [--max-removals COUNT] [--approve-removals FINGERPRINT] [--retain-change-generations COUNT]|cmdb-preview TENANT PROJECT|cmdb-status TENANT PROJECT|cmdb-changes TENANT PROJECT AFTER_GENERATION [--limit COUNT] [--after-change SEQUENCE]|cmdb-export TENANT PROJECT|cmdb-verify-export TENANT PROJECT FILE|cmdb-consumer-migrate|cmdb-consumer-restore TENANT PROJECT FILE|cmdb-consumer-rebase TENANT PROJECT FILE [--approve FINGERPRINT]|cmdb-consume TENANT PROJECT|cmdb-consumer-status TENANT PROJECT|kvm COMMAND TENANT PROJECT SITE|identity {bootstrap,register-human,human-get,human-set,tenant-admin-get,tenant-admin-set,history}|tenant COMMAND TENANT|migrate|api|ingress|probe {ready,live}|preflight-cloud [TENANT PROJECT]|verify-inventory-preservation TENANT PROJECT [--baseline FILE]|preflight-workload-scale TENANT PROJECT|preflight-node-drain TENANT PROJECT|verify-workload-convergence TENANT PROJECT OPERATION|verify-workload-restart TENANT PROJECT OPERATION|verify-cronjob-suspension TENANT PROJECT OPERATION|verify-load-balancer-tls TENANT PROJECT OPERATION|verify-bucket-setting TENANT PROJECT OPERATION|verify-database-rename TENANT PROJECT OPERATION|verify-cache-rename TENANT PROJECT OPERATION|verify-database-backup TENANT PROJECT OPERATION|verify-database-recovery TENANT PROJECT OPERATION|database-recovery-data {baseline RUN_ID,attest}|cache-recovery-data {sample RUN_ID KEY,baseline RUN_ID,markers RUN_ID,attest}|verify-cache-backup TENANT PROJECT OPERATION|verify-cache-recovery TENANT PROJECT OPERATION|verify-node-drain TENANT PROJECT OPERATION|verify-node-scheduling TENANT PROJECT OPERATION [--workloads-stdin]|verify-redfish-hardware TENANT PROJECT ACCOUNT SITE SYSTEM_UUID|" + cloud.RedfishSubscriptionUsage + "|" + cloud.RedfishDeliveryEvidenceUsage + "|controller|workload-controller|kvm-evacuation-controller|alert-controller|idle-controller|idle-schedule TENANT ACCOUNT REGION INSTANCE DURATION_OR_OFF|billing-pull-controller|billing-pull[-status|-source|-replay|-evidence] TENANT PROJECT ACCOUNT PERIOD SOURCE ...|worker|operation-recovery {status,freeze,preview,thaw}|admission-archive {migrate,serve,export SOURCE FROM THROUGH,proof SOURCE,audit SOURCE CUTOFF}|sessions-purge|inventory-events-purge|operations COMMAND TENANT PROJECT|governance COMMAND TENANT PROJECT|cloud-accounts COMMAND TENANT PROJECT|audit {list,export} TENANT PROJECT|assets {list,changes,topology,export,export-large,assign-ownership,desired-power,desired-power-set,power-management,power-management-set,volume-management,volume-management-set,network-management,network-management-set,management,management-set,takeover,takeover-request,takeover-review,takeover-list,takeover-history,takeover-get,power-drift} TENANT PROJECT|catalog COMMAND TENANT PROJECT|alerts COMMAND TENANT PROJECT|console-grants COMMAND TENANT PROJECT|event-publisher [live|backfill]|event-{register,disable,failures,reconcile} SINK|event-verify-node-alert SINK|event-retry SINK EVENT_ID|event-backfill-tickets SINK [--limit COUNT]|event-backfill-terminal SINK --from TIME --until TIME [--limit COUNT]|ticket-bridge|verify-{openstack,aws,tencent,alibaba,huawei,vsphere,redfish} TENANT ACCOUNT|scan-{openstack,aws,tencent,alibaba,huawei,vsphere,redfish} TENANT ACCOUNT REGION KIND (or append ASSET_ID for a public-cloud load-balancer, database-instance, cache-instance, kubernetes-cluster or object-bucket absence check)|refresh-{tencent,alibaba,huawei}-load-balancer TENANT ACCOUNT REGION ASSET_ID [--include-backends]|refresh-{tencent,alibaba,huawei}-database-{backups,restore-windows} TENANT ACCOUNT REGION ASSET_ID|refresh-{tencent,alibaba,huawei}-dns-zone TENANT ACCOUNT ZONE_ID|refresh-{tencent,alibaba,huawei}-bucket-{versioning,encryption,replication,lifecycle,retention} TENANT ACCOUNT ASSET_ID|refresh-{tencent,alibaba,huawei}-cluster-{node-pools,workloads} TENANT ACCOUNT REGION CLUSTER_ID")
	}
	if args[0] == "ingress" {
		return runAPIIngress(parent, os.Getenv)
	}
	if args[0] == "cache-recovery-data" {
		return commands.RunCacheRecoveryData(args[1:], os.Stdin, os.Stdout)
	}
	if args[0] == "database-recovery-data" {
		return commands.RunDatabaseRecoveryData(args[1:], os.Stdin, os.Stdout)
	}
	if args[0] == "preflight-cloud" && len(args) == 1 {
		return commands.RunCloudPreflight(parent, os.Getenv, os.Stdin, os.Stdout, nil)
	}
	if args[0] == "probe" {
		return runAPIProbe(parent, args[1], os.Getenv)
	}
	if strings.HasPrefix(args[0], "cmdb-") {
		return commands.RunCMDB(parent, args, os.Getenv, os.Stdout)
	}
	if args[0] == "admission-archive" {
		return runAdmissionArchive(parent, args[1:], os.Getenv, os.Stdin, os.Stdout)
	}
	if args[0] == "ticket-bridge" {
		return runTicketBridge(parent, os.Getenv("CLOUD_MANAGER_TICKET_BRIDGE_PROFILE"))
	}
	if args[0] == "verify-hybrid-capacity" {
		return commands.RunHybridCapacity(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "local-kubernetes" {
		return localruntime.RunKubernetesRelease(parent, args[1:], os.Stdout)
	}
	if args[0] == "local-vm" {
		return localruntime.RunVM(parent, args[1:], os.Stdout)
	}
	if args[0] == "local-compose" {
		return localruntime.RunCompose(parent, args[1:], os.Stdout)
	}
	if args[0] == "local-connectors" {
		return localruntime.Run(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "kvm" {
		return kvmapp.RunKVMClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "operations" {
		return commands.RunOperationsClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "billing" {
		return commands.RunBillingClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "governance" {
		switch args[1] {
		case "verify-project-isolation":
			return commands.RunProjectIsolation(parent, args[2:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"),
				os.Getenv("CLOUD_MANAGER_PEER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		case "asset-capacity":
			return commands.RunAssetCapacityClient(parent, args[2:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"),
				os.Getenv("CLOUD_MANAGER_PEER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		}
		return commands.RunGovernanceClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "tenant" {
		return commands.RunTenantClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "cloud-accounts" {
		return commands.RunCloudAccountsClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "audit" {
		return commands.RunAuditClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout, nil)
	}
	if args[0] == "assets" {
		switch args[1] {
		case "desired-power", "desired-power-set", "power-management", "power-management-set":
			return commands.RunDesiredPowerClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		case "volume-management", "volume-management-set":
			return commands.RunVolumeManagementClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		case "network-management", "network-management-set":
			return commands.RunNetworkManagementClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		case "management", "management-set":
			return commands.RunAssetManagementClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		case "takeover", "takeover-request", "takeover-review", "takeover-list", "takeover-history", "takeover-get":
			return commands.RunManagementTakeoverClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
		}
		return commands.RunAssetsClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout, nil)
	}
	if args[0] == "catalog" {
		return commands.RunCatalogClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout, nil)
	}
	if args[0] == "alerts" {
		return commands.RunAlertsClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout, nil)
	}
	if args[0] == "console-grants" {
		return commands.RunNativeClient(parent, args[1:], os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout, nil)
	}
	const databaseVariable = "CLOUD_MANAGER_DATABASE_URL"
	dsn, err := databaseURL(os.Getenv, databaseVariable)
	if err != nil {
		return err
	}
	if dsn == "" {
		return errors.New("CLOUD_MANAGER_DATABASE_URL or CLOUD_MANAGER_DATABASE_URL_FILE is required")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return errors.New("invalid PostgreSQL configuration")
	}
	db := stdlib.OpenDB(*cfg)
	defer func() {
		if err := db.Close(); err != nil {
			retErr = errors.Join(retErr, errors.New("closing storage connection failed"))
		}
	}()
	if err := configureDatabasePool(db, args[0], os.Getenv("CLOUD_MANAGER_DB_MAX_OPEN_CONNS")); err != nil {
		return err
	}
	if args[0] == "preflight-cloud" {
		return commands.RunProjectCloudPreflight(parent, identity.NewAccountAdmin(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv, os.Stdin, os.Stdout, nil)
	}
	if args[0] == "preflight-workload-scale" {
		return cloud.RunWorkloadScalePreflight(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv("CLOUD_MANAGER_WORKER_PROFILES"), os.Stdin, os.Stdout)
	}
	if args[0] == "preflight-node-drain" {
		return cloud.RunNodeDrainPreflight(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv(cloud.ControllerProfilesEnv), os.Stdin, os.Stdout)
	}
	if args[0] == "verify-inventory-preservation" {
		return commands.RunInventoryPreservation(parent, inventory.NewStore(db), args[1:], os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdin, os.Stdout)
	}
	if args[0] == "verify-workload-convergence" {
		return cloud.RunWorkloadConvergence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv("CLOUD_MANAGER_WORKER_PROFILES"), args[3], os.Stdout)
	}
	if args[0] == "verify-workload-restart" {
		return cloud.RunWorkloadRestartEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv("CLOUD_MANAGER_WORKER_PROFILES"), args[3], os.Stdout)
	}
	if args[0] == "verify-cronjob-suspension" {
		return cloud.RunCronJobSuspensionEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv("CLOUD_MANAGER_WORKER_PROFILES"), args[3], os.Stdout)
	}
	if args[0] == "verify-load-balancer-tls" {
		return cloud.RunLoadBalancerTLSEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], cloud.LoadBalancerTLSEvidenceSource{ProfilesPath: os.Getenv(cloud.ControllerProfilesEnv),
				TrafficProfilePath: os.Getenv(cloud.LoadBalancerTLSTrafficProfileEnv)}, os.Stdout)
	}
	if args[0] == "verify-bucket-setting" {
		return cloud.RunBucketSettingEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], os.Getenv(cloud.ControllerProfilesEnv), nil, os.Stdout)
	}
	if args[0] == "verify-database-rename" || args[0] == "verify-cache-rename" {
		kind := provider.DatabaseInstance
		if args[0] == "verify-cache-rename" {
			kind = provider.CacheInstance
		}
		return cloud.RunManagedRenameEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], os.Getenv(cloud.ControllerProfilesEnv), kind, nil, os.Stdout)
	}
	if args[0] == "verify-database-backup" {
		return cloud.RunDatabaseBackupEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], os.Getenv(cloud.ControllerProfilesEnv), nil, os.Stdout)
	}
	if args[0] == "verify-database-recovery" {
		return cloud.RunDatabaseRecoveryEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], os.Getenv(cloud.ControllerProfilesEnv), nil, os.Stdout)
	}
	if args[0] == "verify-cache-recovery" {
		return cloud.RunCacheRecoveryEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], os.Getenv(cloud.ControllerProfilesEnv), nil, os.Stdout)
	}
	if args[0] == "verify-cache-backup" {
		return cloud.RunCacheBackupEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), args[3], os.Getenv(cloud.ControllerProfilesEnv), nil, os.Stdout)
	}
	if args[0] == "verify-node-scheduling" {
		return runNodeSchedulingEvidence(parent, db, args, os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv(cloud.ControllerProfilesEnv),
			os.Stdin, os.Stdout)
	}
	if args[0] == "verify-node-drain" {
		return cloud.RunNodeDrainEvidence(parent, operations.NewStore(db), identity.Scope{Tenant: args[1], Project: args[2]},
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv(cloud.ControllerProfilesEnv), args[3], os.Stdout)
	}
	if args[0] == "identity" {
		return commands.RunIdentityInstall(parent, identity.NewIdentityInstaller(db), args[1:], os.Stdin, os.Stdout)
	}
	if args[0] == "operation-recovery" {
		return commands.RunOperationRecovery(parent, operations.NewStore(db), args[1:], os.Getenv(commands.RecoveryReviewerKeyFile), os.Stdin, os.Stdout)
	}
	if strings.HasPrefix(args[0], "event-") {
		return events.RunEventCommand(parent, db, args, os.Getenv("CLOUD_MANAGER_EVENT_PROFILES"), os.Stdin, os.Stdout)
	}
	if args[0] == "verify-redfish" || args[0] == "scan-redfish" {
		return cloud.RunRedfish(parent, db, args, os.Getenv("CLOUD_MANAGER_REDFISH_PROFILE"), nil)
	}
	if args[0] == "verify-redfish-hardware" {
		return cloud.RunRedfishHardwareEvidence(parent, inventory.NewStore(db), args[1:],
			os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv("CLOUD_MANAGER_REDFISH_PROFILE"), os.Stdout)
	}
	if args[0] == "redfish-subscription" {
		return cloud.RunRedfishSubscription(parent, db, args[1:], os.Getenv("CLOUD_MANAGER_REDFISH_PROFILE"),
			os.Getenv("CLOUD_MANAGER_API_URL"), os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Getenv(cloud.RedfishEventTokenEnv), os.Stdout, nil)
	}
	if args[0] == "verify-redfish-event-delivery" {
		return cloud.RunRedfishDeliveryEvidence(parent, db, args[1:], os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout)
	}
	if args[0] == "verify-kubernetes-site" || args[0] == "scan-kubernetes-site" {
		return cloud.RunKubernetesSite(parent, db, args, os.Getenv(cloud.KubernetesSiteProfileEnv))
	}
	if args[0] == "verify-vsphere" || args[0] == "scan-vsphere" {
		return cloud.RunVSphere(parent, db, args, os.Getenv("CLOUD_MANAGER_VSPHERE_PROFILE"), nil)
	}
	if args[0] == "verify-openstack" || args[0] == "scan-openstack" {
		return cloud.RunOpenStack(parent, db, args, os.Getenv("CLOUD_MANAGER_OPENSTACK_PROFILE"), nil)
	}
	if args[0] == "verify-aws" || args[0] == "scan-aws" {
		return cloud.RunAWS(parent, db, args, os.Getenv("CLOUD_MANAGER_AWS_PROFILE"))
	}
	if name, variable := cloud.PublicCloudCommand(args[0]); name != "" {
		return cloud.RunPublicCloud(parent, db, args, name, os.Getenv(variable), nil)
	}
	if args[0] == "worker" {
		cfg := cloud.WorkerConfig{
			Profiles: os.Getenv("CLOUD_MANAGER_WORKER_PROFILES"),
			Mode:     os.Getenv("CLOUD_MANAGER_WORKER_MODE"),
			Tenant:   os.Getenv("CLOUD_MANAGER_WORKER_TENANT"),
			Pool:     os.Getenv("CLOUD_MANAGER_WORKER_POOL"),
		}
		if len(args) > 1 && args[1] == "resize-witness" {
			return commands.RunResizeWitnessWorker(parent, db, cfg, args[2:], os.Getenv("CLOUD_MANAGER_API_URL"),
				os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout)
		}
		if len(args) > 1 {
			return commands.RunReceiptWitnessWorker(parent, db, cfg, args[2:], os.Getenv("CLOUD_MANAGER_API_URL"),
				os.Getenv("CLOUD_MANAGER_API_TOKEN"), os.Stdout)
		}
		return cloud.RunWorker(parent, db, cfg)
	}
	if args[0] == "controller" || args[0] == "workload-controller" {
		watchOnly := args[0] == "workload-controller"
		var dispatchLog io.Writer
		if os.Getenv("CLOUD_MANAGER_CONTROLLER_DISPATCH_LOG") == "1" {
			dispatchLog = os.Stdout
		}
		return cloud.RunController(parent, db, os.Getenv(cloud.ControllerProfilesEnv), watchOnly, dispatchLog)
	}
	if strings.HasPrefix(args[0], "billing-pull") {
		return billingservice.RunBillingPull(parent, db, args, os.Getenv(billingservice.BillingPullProfiles), os.Stdout, nil)
	}
	if args[0] == "idle-controller" || args[0] == "idle-schedule" {
		return cloud.RunIdleCommand(parent, db, args, os.Getenv("CLOUD_MANAGER_IDLE_PROFILES"), nil)
	}
	if args[0] == "kvm-evacuation-controller" {
		if err := kvm.NewStore(db).RunEvacuationController(parent); err != nil {
			return errors.New("KVM evacuation controller storage unavailable")
		}
		return nil
	}
	if args[0] == "alert-controller" {
		if err := alertservice.RunController(parent, db); err != nil {
			return errors.New("project alert evaluation unavailable")
		}
		return nil
	}
	if args[0] == "api" {
		addr := apiListenAddress(os.Getenv)
		console, err := consolehttp.LoadConsoleConfig(os.Getenv)
		if err != nil {
			return err
		}
		if err := consolehttp.ConfigureNativeConsole(console, os.Getenv("CLOUD_MANAGER_NATIVE_CONSOLE_PROFILES"), parent.Done()); err != nil {
			return err
		}
		var standby *sql.DB
		dsn, err := databaseURL(os.Getenv, "CLOUD_MANAGER_OPERATION_STANDBY_DATABASE_URL")
		if err != nil {
			return err
		}
		if dsn != "" {
			cfg, err := pgx.ParseConfig(dsn)
			if err != nil {
				return errors.New("invalid operation standby database configuration")
			}
			standby = pgstandby.Open(*cfg)
			defer func() {
				if err := standby.Close(); err != nil {
					retErr = errors.Join(retErr, errors.New("closing operation standby database failed"))
				}
			}()
		}
		history, err := loadPodHistory(os.Getenv("CLOUD_MANAGER_POD_HISTORY_PROFILE"))
		if err != nil {
			return err
		}
		defer history.CloseIdleConnections()
		app, err := routers.NewAPIWithPodHistory(db, addr, console, operations.NewAdmissionStandby(standby), history)
		if err != nil {
			return err
		}
		if console != nil {
			if err := console.ConfigureTLS(app); err != nil {
				return err
			}
		}
		return app.RunContext(parent, 10*time.Second)
	}
	if args[0] == "migrate" {
		return MigrateCloudManager(parent, db)
	}
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	if args[0] == "sessions-purge" {
		removed, err := identity.NewBrowserSessions(db).PurgeExpired(ctx)
		if err != nil {
			return errors.New("browser session cleanup failed")
		}
		_, err = fmt.Fprintln(os.Stdout, removed)
		return err
	}
	if args[0] == "inventory-events-purge" {
		removed, err := controller.NewStore(db).PurgeExpiredInventoryEvents(ctx)
		if err != nil {
			return errors.New("inventory event receipt cleanup failed")
		}
		_, err = fmt.Fprintln(os.Stdout, removed)
		return err
	}
	return billingservice.RunBillingStorageCommand(ctx, db, args, os.Stdout)
}

func MigrateCloudManager(parent context.Context, db *sql.DB) error {
	schemaCtx, cancel := context.WithTimeout(parent, time.Minute)
	err := MigrateCloudManagerSchema(schemaCtx, db)
	cancel()
	if err != nil {
		return err
	}
	indexCtx, end := context.WithTimeout(parent, 30*time.Minute)
	defer end()
	err = operations.MigrateWorkerTenantIndexes(indexCtx, db)
	switch {
	case errors.Is(err, operations.ErrWorkerTenantIndexConflict):
		return operations.ErrWorkerTenantIndexConflict
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("tenant worker index migration interrupted")
	case err != nil:
		return errors.New("tenant worker index migration failed")
	}
	err = operations.MigrateLatencyCohortIndex(indexCtx, db)
	switch {
	case errors.Is(err, operations.ErrLatencyCohortIndexConflict):
		return operations.ErrLatencyCohortIndexConflict
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("operation latency cohort index migration interrupted")
	case err != nil:
		return errors.New("operation latency cohort index migration failed")
	}
	err = inventory.MigrateInstanceSearchIndex(indexCtx, db)
	switch {
	case errors.Is(err, inventory.ErrInstanceSearchIndexConflict):
		return inventory.ErrInstanceSearchIndexConflict
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("inventory instance search index migration interrupted")
	case err != nil:
		return errors.New("inventory instance search index migration failed")
	}
	err = identity.MigrateHumanIdentityIndexes(indexCtx, db)
	switch {
	case errors.Is(err, identity.ErrHumanIdentityIndexConflict):
		return identity.ErrHumanIdentityIndexConflict
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("human identity index migration interrupted")
	case err != nil:
		return errors.New("human identity index migration failed")
	}
	err = delivery.MigrateDeliveryLaneIndex(indexCtx, db)
	switch {
	case errors.Is(err, delivery.ErrDeliveryLaneIndexConflict):
		return delivery.ErrDeliveryLaneIndexConflict
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return errors.New("event delivery lane index migration interrupted")
	case err != nil:
		return errors.New("event delivery lane index migration failed")
	default:
		return nil
	}
}

func MigrateCloudManagerSchema(ctx context.Context, db *sql.DB) error {
	if err := identity.Migrate(ctx, db); err != nil {
		return errors.New("identity migration failed")
	}
	if err := inventory.Migrate(ctx, db); err != nil {
		return errors.New("inventory migration failed")
	}
	if err := identity.MigrateServiceTokens(ctx, db); err != nil {
		return errors.New("service token migration failed")
	}
	if err := cloud.MigrateController(ctx, db); err != nil {
		return err
	}
	if err := identity.MigrateAccounts(ctx, db); err != nil {
		return errors.New("account events migration failed")
	}
	if err := operations.Migrate(ctx, db); err != nil {
		return errors.New("instance operation migration failed")
	}
	if err := identity.MigrateBrowserSessions(ctx, db); err != nil {
		return errors.New("browser session migration failed")
	}
	if err := audit.Migrate(ctx, db); err != nil {
		return errors.New("project audit migration failed")
	}
	if err := alerts.Migrate(ctx, db); err != nil {
		return errors.New("project alert migration failed")
	}
	if err := delivery.MigrateSMTP(ctx, db); err != nil {
		return errors.New("alert SMTP destination migration failed")
	}
	if err := nativeconsole.Migrate(ctx, db); err != nil {
		return errors.New("native console migration failed")
	}
	if err := billing.Migrate(ctx, db); err != nil {
		return errors.New("billing ledger migration failed")
	}
	if err := billing.MigrateBudgets(ctx, db); err != nil {
		return errors.New("billing budget migration failed")
	}
	if err := billing.MigrateProjectBudgets(ctx, db); err != nil {
		return errors.New("project billing budget migration failed")
	}
	if err := alerts.MigrateBucketProtection(ctx, db); err != nil {
		return errors.New("object bucket protection alert migration failed")
	}
	if err := billing.MigrateAllocations(ctx, db); err != nil {
		return errors.New("billing allocation migration failed")
	}
	if err := billing.MigrateCostCenterBudgets(ctx, db); err != nil {
		return errors.New("billing cost center budget migration failed")
	}
	if err := billing.MigratePulls(ctx, db); err != nil {
		return errors.New("billing pull migration failed")
	}
	if err := inventory.MigrateTagPolicies(ctx, db); err != nil {
		return errors.New("tag policy migration failed")
	}
	if err := inventory.MigrateTagPolicyAlerts(ctx, db); err != nil {
		return errors.New("tag policy alert migration failed")
	}
	if err := alerts.MigrateOperationQueue(ctx, db); err != nil {
		return errors.New("operation queue alert migration failed")
	}
	if err := inventory.MigrateIdleAnalysis(ctx, db); err != nil {
		return errors.New("instance idle analysis migration failed")
	}
	if err := operations.MigrateChangeTicketEvents(ctx, db); err != nil {
		return errors.New("change ticket events migration failed")
	}
	if err := operations.MigrateDatabaseRenameEvents(ctx, db); err != nil {
		return errors.New("database rename events migration failed")
	}
	if err := operations.MigrateCacheRenameEvents(ctx, db); err != nil {
		return errors.New("cache rename events migration failed")
	}
	if err := operations.MigrateBareMetalPower(ctx, db); err != nil {
		return errors.New("bare-metal power migration failed")
	}
	if err := identity.MigrateAccountWriteMode(ctx, db); err != nil {
		return errors.New("account write mode migration failed")
	}
	if err := operations.MigrateBareMetalPXE(ctx, db); err != nil {
		return errors.New("bare-metal PXE migration failed")
	}
	if err := operations.MigrateVolumeResize(ctx, db); err != nil {
		return errors.New("volume resize migration failed")
	}
	if err := operations.MigrateVolumeCreation(ctx, db); err != nil {
		return errors.New("volume creation migration failed")
	}
	if err := operations.MigrateVolumeRelease(ctx, db); err != nil {
		return errors.New("volume release migration failed")
	}
	if err := operations.MigrateInstanceResize(ctx, db); err != nil {
		return errors.New("instance resize migration failed")
	}
	if err := inventory.MigrateInstanceResizeOptions(ctx, db); err != nil {
		return errors.New("instance resize options migration failed")
	}
	if err := operations.MigrateBucketVersioning(ctx, db); err != nil {
		return errors.New("bucket versioning change migration failed")
	}
	if err := operations.MigrateBucketEncryptionEnable(ctx, db); err != nil {
		return errors.New("bucket encryption enable migration failed")
	}
	if err := operations.MigrateDNSRecordUpdate(ctx, db); err != nil {
		return errors.New("DNS record update migration failed")
	}
	if err := operations.MigrateDNSCNAME(ctx, db); err != nil {
		return errors.New("DNS CNAME operation migration failed")
	}
	if err := operations.MigrateDNSMX(ctx, db); err != nil {
		return errors.New("DNS MX operation migration failed")
	}
	if err := operations.MigrateDNSTXT(ctx, db); err != nil {
		return errors.New("DNS TXT operation migration failed")
	}
	if err := billing.MigrateAllocationPublish(ctx, db); err != nil {
		return errors.New("billing allocation publish migration failed")
	}
	if err := inventory.MigrateDatabaseBackups(ctx, db); err != nil {
		return errors.New("database backup migration failed")
	}
	if err := inventory.MigrateDatabaseRestoreWindows(ctx, db); err != nil {
		return errors.New("database restore window migration failed")
	}
	if err := inventory.MigrateDatabaseProtection(ctx, db); err != nil {
		return errors.New("database protection migration failed")
	}
	if err := alerts.MigrateDatabaseProtection(ctx, db); err != nil {
		return errors.New("database protection alert migration failed")
	}
	if err := operations.MigrateDatabaseRecovery(ctx, db); err != nil {
		return errors.New("database recovery migration failed")
	}
	if err := operations.MigrateBareMetalDeployments(ctx, db); err != nil {
		return errors.New("bare-metal deployment migration failed")
	}
	if err := operations.MigrateBareMetalReclaims(ctx, db); err != nil {
		return errors.New("bare-metal reclaim migration failed")
	}
	if err := operations.MigrateBareMetalReclaimRecoveries(ctx, db); err != nil {
		return errors.New("bare-metal reclaim recovery migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.RedfishSubscriptionGuardsMigration); err != nil {
		return errors.New("bare-metal event subscription guards migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.RedfishSubscriptionRecoveryMigration); err != nil {
		return errors.New("bare-metal event subscription recovery migration failed")
	}
	if err := operations.MigrateBudget(ctx, db); err != nil {
		return errors.New("project operation budget migration failed")
	}
	if err := identity.MigrateProjectMemberAdmin(ctx, db); err != nil {
		return errors.New("project member administration migration failed")
	}
	if err := identity.MigrateProjectServiceAccounts(ctx, db); err != nil {
		return errors.New("project service account migration failed")
	}
	if err := identity.MigrateIdentityInstall(ctx, db); err != nil {
		return errors.New("identity provisioning migration failed")
	}
	if err := identity.MigrateHumanIdentityState(ctx, db); err != nil {
		return errors.New("human identity state migration failed")
	}
	if err := identity.MigrateTenantOrganizations(ctx, db); err != nil {
		return errors.New("tenant organizations migration failed")
	}
	if err := kvm.Migrate(ctx, db); err != nil {
		return errors.New("KVM placement migration failed")
	}
	if err := alerts.MigrateInstancePowerDrift(ctx, db); err != nil {
		return errors.New("instance power drift alert migration failed")
	}
	if err := dbschema.Apply(ctx, db, dbschema.OperationAdmissionArchiveMigration); err != nil {
		return errors.New("operation admission archive migration failed")
	}
	if err := dbschema.Apply(ctx, db, dbschema.OperationAdmissionTargetsMigration); err != nil {
		return errors.New("operation admission targets migration failed")
	}
	if err := inventory.MigrateBucketACL(ctx, db); err != nil {
		return errors.New("object bucket ACL migration failed")
	}
	if err := inventory.MigrateBucketPublicAccessBlock(ctx, db); err != nil {
		return errors.New("object bucket public access block migration failed")
	}
	if err := inventory.MigrateCacheBackups(ctx, db); err != nil {
		return errors.New("cache backup migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteNodesMigration); err != nil {
		return errors.New("site node inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteClaimsMigration); err != nil {
		return errors.New("site storage inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteServicesMigration); err != nil {
		return errors.New("site service inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteIngressesMigration); err != nil {
		return errors.New("site ingress inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteNamespacePoliciesMigration); err != nil {
		return errors.New("site namespace policy inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteWorkloadPoliciesMigration); err != nil {
		return errors.New("site workload policy inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteNetworkPoliciesMigration); err != nil {
		return errors.New("site network policy inventory migration failed")
	}
	if err := inventory.MigrateBucketReplication(ctx, db); err != nil {
		return errors.New("object bucket replication migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteStorageClassesMigration); err != nil {
		return errors.New("site storage class inventory migration failed")
	}
	if err := dbschema.Apply(ctx, db, controller.SiteVolumeSnapshotsMigration); err != nil {
		return errors.New("site volume snapshot inventory migration failed")
	}
	if err := inventory.MigrateBucketLifecycle(ctx, db); err != nil {
		return errors.New("object bucket lifecycle migration failed")
	}
	if err := inventory.MigrateBucketRetention(ctx, db); err != nil {
		return errors.New("object bucket retention migration failed")
	}
	if err := inventory.MigrateCacheProtection(ctx, db); err != nil {
		return errors.New("cache protection migration failed")
	}
	if err := operations.MigrateCacheBackupCreation(ctx, db); err != nil {
		return errors.New("cache backup operation migration failed")
	}
	if err := operations.MigrateTencentCacheBackup(ctx, db); err != nil {
		return errors.New("tencent cache backup operation migration failed")
	}
	if err := operations.MigrateAlibabaCacheBackup(ctx, db); err != nil {
		return errors.New("alibaba cache backup operation migration failed")
	}
	if err := operations.MigrateAlibabaCacheBackupCheckpoints(ctx, db); err != nil {
		return errors.New("alibaba cache backup checkpoints migration failed")
	}
	if err := operations.MigrateCacheRecovery(ctx, db); err != nil {
		return errors.New("cache recovery migration failed")
	}
	if err := operations.MigrateBucketPublicAccessBlockEnable(ctx, db); err != nil {
		return errors.New("bucket public access block operation migration failed")
	}
	if err := alerts.MigrateBucketPublicAccessBlockAlerts(ctx, db); err != nil {
		return errors.New("bucket public access block alert migration failed")
	}
	if err := alerts.MigrateBareMetalHealth(ctx, db); err != nil {
		return errors.New("bare-metal health alert migration failed")
	}
	if err := alerts.MigrateKubernetesNodeAlerts(ctx, db); err != nil {
		return errors.New("site node alert migration failed")
	}
	if err := alerts.MigrateInventoryResolution(ctx, db); err != nil {
		return errors.New("inventory alert resolution migration failed")
	}
	if err := alerts.MigrateKubernetesNodeConditions(ctx, db); err != nil {
		return errors.New("site node condition alert migration failed")
	}
	if err := alerts.MigrateBareMetalStorageHealth(ctx, db); err != nil {
		return errors.New("bare-metal storage health alert migration failed")
	}
	if err := alerts.MigrateBareMetalChassisHealth(ctx, db); err != nil {
		return errors.New("bare-metal chassis health alert migration failed")
	}
	if err := alerts.MigrateKubernetesRolloutAlerts(ctx, db); err != nil {
		return errors.New("deployment rollout alert migration failed")
	}
	if err := alerts.MigrateKubernetesJobAlerts(ctx, db); err != nil {
		return errors.New("job alert migration failed")
	}
	if err := inventory.MigrateKubernetesJobFailureObservations(ctx, db); err != nil {
		return errors.New("job watch failure observation migration failed")
	}
	if err := alerts.MigrateBareMetalTemperatureHealth(ctx, db); err != nil {
		return errors.New("bare-metal temperature health alert migration failed")
	}
	if err := alerts.MigrateBucketDataProtectionAlerts(ctx, db); err != nil {
		return errors.New("bucket data protection alert migration failed")
	}
	if err := alerts.MigrateBareMetalMemoryHealth(ctx, db); err != nil {
		return errors.New("bare-metal memory health alert migration failed")
	}
	if err := alerts.MigrateBareMetalProcessorHealth(ctx, db); err != nil {
		return errors.New("bare-metal processor health alert migration failed")
	}
	if err := operations.MigrateDatabaseBackupCreation(ctx, db); err != nil {
		return errors.New("database backup operation migration failed")
	}
	if err := operations.MigrateAlibabaDatabaseBackup(ctx, db); err != nil {
		return errors.New("database backup operation migration for Alibaba Cloud failed")
	}
	if err := operations.MigrateTencentDatabaseBackup(ctx, db); err != nil {
		return errors.New("database backup operation migration for Tencent Cloud failed")
	}
	if err := operations.MigrateRDSDatabaseBackupEngines(ctx, db); err != nil {
		return errors.New("database backup engine migration failed")
	}
	if err := operations.MigrateDatabaseRecoveryBackups(ctx, db); err != nil {
		return errors.New("database recovery backup migration failed")
	}
	if err := operations.MigrateHuaweiDatabaseRecoveryEngines(ctx, db); err != nil {
		return errors.New("database recovery engine migration for Huawei Cloud failed")
	}
	if err := operations.MigrateTencentPostgresRecovery(ctx, db); err != nil {
		return errors.New("database recovery migration for Tencent PostgreSQL failed")
	}
	if err := operations.MigrateAlibabaPostgresRecovery(ctx, db); err != nil {
		return errors.New("database recovery migration for Alibaba Cloud PostgreSQL failed")
	}
	if err := operations.MigrateAlibabaSQLServerRecovery(ctx, db); err != nil {
		return errors.New("database recovery migration for Alibaba Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerRecovery(ctx, db); err != nil {
		return errors.New("database recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerPointRecovery(ctx, db); err != nil {
		return errors.New("database point recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerSelectedRecovery(ctx, db); err != nil {
		return errors.New("selected database recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerFileRecovery(ctx, db); err != nil {
		return errors.New("database file recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerRegionalRecovery(ctx, db); err != nil {
		return errors.New("regional database recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerRegionalPointRecovery(ctx, db); err != nil {
		return errors.New("regional database point recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateTencentSQLServerRegionalFileRecovery(ctx, db); err != nil {
		return errors.New("regional database file recovery migration for Tencent Cloud SQL Server failed")
	}
	if err := operations.MigrateWorkloadOperations(ctx, db); err != nil {
		return errors.New("workload operation migration failed")
	}
	if err := operations.MigrateDNSCAA(ctx, db); err != nil {
		return errors.New("DNS CAA operation migration failed")
	}
	if err := operations.MigrateSecurityRuleIPv6(ctx, db); err != nil {
		return errors.New("IPv6 security group rule migration failed")
	}
	if err := localruntime.Migrate(ctx, db); err != nil {
		return errors.New("local connector migration failed")
	}
	if err := podmonitor.Migrate(ctx, db); err != nil {
		return err
	}
	if err := localruntime.MigrateContainerAlerts(ctx, db); err != nil {
		return err
	}
	if err := alerts.MigrateNotificationGroups(ctx, db); err != nil {
		return errors.New("alert notification group migration failed")
	}
	if err := alerts.MigrateMaintenance(ctx, db); err != nil {
		return fmt.Errorf("alert maintenance migration: %w", err)
	}
	if err := alerts.MigrateDeliveryRetries(ctx, db); err != nil {
		return fmt.Errorf("alert delivery retries migration: %w", err)
	}
	if err := localruntime.MigrateWebsiteTrafficAlerts(ctx, db); err != nil {
		return errors.New("website traffic alert migration failed")
	}
	if err := localruntime.MigrateFirewallScanAlerts(ctx, db); err != nil {
		return errors.New("firewall scan alert migration failed")
	}
	if err := localruntime.MigrateWebsiteCertificates(ctx, db); err != nil {
		return fmt.Errorf("website certificate migration: %w", err)
	}
	if err := localruntime.MigrateHostThresholdAlerts(ctx, db); err != nil {
		return fmt.Errorf("host threshold alert migration: %w", err)
	}
	if err := localruntime.MigrateMonitorFreshnessAlerts(ctx, db); err != nil {
		return fmt.Errorf("monitor freshness alert migration: %w", err)
	}
	if err := localruntime.MigrateWorkloadSourceAlerts(ctx, db); err != nil {
		return fmt.Errorf("workload source alert migration: %w", err)
	}
	if err := localruntime.MigrateWebsiteTrafficSourceHealth(ctx, db); err != nil {
		return fmt.Errorf("website traffic source health migration: %w", err)
	}
	if err := localruntime.MigrateIntegrityAlerts(ctx, db); err != nil {
		return fmt.Errorf("site integrity alert migration: %w", err)
	}
	if err := localruntime.MigrateWebsiteTrafficDaily(ctx, db); err != nil {
		return fmt.Errorf("website traffic daily migration: %w", err)
	}
	if err := localruntime.MigrateWebsiteGatewayBlocks(ctx, db); err != nil {
		return fmt.Errorf("website gateway blocks migration: %w", err)
	}
	if err := localruntime.MigrateWebsiteGatewayRules(ctx, db); err != nil {
		return fmt.Errorf("website gateway rules migration: %w", err)
	}
	if err := localruntime.MigrateFirewallScanCorrelation(ctx, db); err != nil {
		return fmt.Errorf("firewall scan correlation migration: %w", err)
	}
	if err := localruntime.MigrateFirewallCorrelationAlerts(ctx, db); err != nil {
		return fmt.Errorf("firewall correlation alerts migration: %w", err)
	}
	if err := localruntime.MigrateSiteMalwareAlerts(ctx, db); err != nil {
		return fmt.Errorf("site malware alerts migration: %w", err)
	}
	if err := localruntime.MigrateGatewayReleasePreflight(ctx, db); err != nil {
		return fmt.Errorf("gateway release preflight migration: %w", err)
	}
	if err := localruntime.MigrateHostDetailThresholdAlerts(ctx, db); err != nil {
		return fmt.Errorf("host detail threshold alert migration: %w", err)
	}
	if err := podmonitor.MigrateThresholds(ctx, db); err != nil {
		return fmt.Errorf("pod namespace threshold alert migration: %w", err)
	}
	if err := localruntime.MigrateContainerThresholds(ctx, db); err != nil {
		return fmt.Errorf("container group threshold alert migration: %w", err)
	}
	if err := localruntime.MigrateHostPressureThresholdAlerts(ctx, db); err != nil {
		return fmt.Errorf("host pressure threshold alert migration: %w", err)
	}
	if err := localruntime.MigrateProtectionScheduleAlerts(ctx, db); err != nil {
		return fmt.Errorf("protection schedule alert migration: %w", err)
	}
	if err := localruntime.MigrateHostIOThresholdAlerts(ctx, db); err != nil {
		return fmt.Errorf("host I/O threshold alert migration: %w", err)
	}
	if err := localruntime.MigrateHostServiceRestartAlerts(ctx, db); err != nil {
		return fmt.Errorf("host service restart alert migration: %w", err)
	}
	if err := localruntime.MigrateWebsiteTrafficDiagnostics(ctx, db); err != nil {
		return fmt.Errorf("website traffic diagnostics migration: %w", err)
	}
	if err := localruntime.MigrateMySQLArchiveAlerts(ctx, db); err != nil {
		return fmt.Errorf("MySQL archive alert migration: %w", err)
	}
	if err := localruntime.MigratePostgresWALAlerts(ctx, db); err != nil {
		return fmt.Errorf("PostgreSQL WAL alert migration: %w", err)
	}
	if err := localruntime.MigrateRecoveryAlerts(ctx, db); err != nil {
		return fmt.Errorf("recovery alert migration: %w", err)
	}
	if err := operations.MigrateLoadBalancerTLSPolicy(ctx, db); err != nil {
		return errors.New("load balancer TLS policy migration failed")
	}
	return nil
}

func ValidCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "verify-hybrid-capacity":
		return commands.ValidHybridCapacityArgs(args[1:])
	case "local-kubernetes":
		return localruntime.ValidKubernetesReleaseCommand(args[1:])
	case "local-vm":
		return localruntime.ValidVMCommand(args[1:])
	case "local-compose":
		return localruntime.ValidComposeCommand(args[1:])
	case "local-connectors":
		return localruntime.ValidCommand(args[1:])
	case "cache-recovery-data":
		return commands.ValidCacheRecoveryDataCommand(args[1:])
	case "database-recovery-data":
		return commands.ValidDatabaseRecoveryDataCommand(args[1:])
	case "preflight-cloud":
		return len(args) == 1 || (len(args) == 3 && models.ValidRequestSegment(args[1]) && models.ValidRequestSegment(args[2]))
	case "verify-inventory-preservation":
		return commands.ValidInventoryPreservationCommand(args[1:])
	case "verify-redfish-hardware":
		return cloud.ValidRedfishHardwareEvidenceArgs(args[1:])
	case "redfish-subscription":
		return cloud.ValidRedfishSubscriptionArgs(args[1:])
	case "verify-redfish-event-delivery":
		return cloud.ValidRedfishDeliveryEvidenceArgs(args[1:])
	case "verify-node-scheduling":
		return (len(args) == 4 || (len(args) == 5 && args[4] == "--workloads-stdin")) &&
			models.ValidRequestSegment(args[1]) && models.ValidRequestSegment(args[2]) && models.ValidRequestSegment(args[3])
	case "verify-workload-convergence", "verify-workload-restart", "verify-cronjob-suspension", "verify-node-drain", "verify-load-balancer-tls", "verify-bucket-setting", "verify-database-rename", "verify-cache-rename", "verify-database-backup", "verify-database-recovery", "verify-cache-backup", "verify-cache-recovery":
		return len(args) == 4 && models.ValidRequestSegment(args[1]) && models.ValidRequestSegment(args[2]) && models.ValidRequestSegment(args[3])
	case "preflight-workload-scale", "preflight-node-drain":
		return len(args) == 3 && models.ValidRequestSegment(args[1]) && models.ValidRequestSegment(args[2])
	case "probe":
		return len(args) == 2 && (args[1] == "ready" || args[1] == "live")
	case "identity":
		return commands.ValidIdentityInstallCommand(args[1:])
	case "tenant":
		return len(args) >= 3
	case "cmdb-migrate":
		return len(args) == 1
	case "cmdb-sync":
		return len(args) >= 3
	case "cmdb-preview", "cmdb-status", "cmdb-export":
		return len(args) == 3
	case "cmdb-verify-export":
		return len(args) == 4
	case "cmdb-changes":
		return len(args) >= 4
	case "cmdb-consumer-migrate", "cmdb-consumer-restore", "cmdb-consumer-rebase", "cmdb-consumer-status", "cmdb-consume":
		return commands.ValidCMDBConsumerCommand(args)
	case "admission-archive":
		return validAdmissionArchiveCommand(args[1:])
	case "operation-recovery":
		return commands.ValidOperationRecoveryCommand(args[1:])
	case "worker":
		return len(args) == 1 || (len(args) >= 5 && (args[1] == "receipt-witness" || args[1] == "resize-witness"))
	case "migrate", "api", "ingress", "controller", "workload-controller", "kvm-evacuation-controller", "alert-controller", "idle-controller", "billing-pull-controller", "ticket-bridge", "sessions-purge", "inventory-events-purge":
		return len(args) == 1
	case "event-publisher":
		return len(args) == 1 || (len(args) == 2 && delivery.PublisherLane(args[1]).Valid())
	case "event-register", "event-disable", "event-failures", "event-reconcile", "event-verify-node-alert":
		return len(args) == 2
	case "event-backfill-tickets":
		return len(args) == 2 || (len(args) == 4 && args[2] == "--limit")
	case "event-backfill-terminal":
		return len(args) >= 2 && events.ValidTerminalBackfillArgs(args[2:])
	case "verify-kubernetes-site", "verify-redfish", "verify-vsphere", "verify-openstack", "verify-aws", "verify-tencent", "verify-alibaba", "verify-huawei", "event-retry":
		return len(args) == 3
	case "scan-openstack", "scan-aws", "scan-vsphere", "scan-redfish", "scan-kubernetes-site":
		return len(args) == 5
	case "scan-tencent", "scan-alibaba", "scan-huawei":
		return len(args) == 5 || (len(args) == 6 && cloud.PublicCloudMissingKind(provider.Kind(args[4])) && args[5] != "")
	case "refresh-tencent-cache-backups", "refresh-alibaba-cache-backups", "refresh-huawei-cache-backups":
		return len(args) == 5 && args[4] != ""
	case "refresh-tencent-database-backups", "refresh-alibaba-database-backups", "refresh-huawei-database-backups",
		"refresh-tencent-database-restore-windows", "refresh-alibaba-database-restore-windows", "refresh-huawei-database-restore-windows":
		return len(args) == 5
	case "refresh-tencent-load-balancer", "refresh-alibaba-load-balancer", "refresh-huawei-load-balancer":
		return (len(args) == 5 || (len(args) == 6 && args[5] == "--include-backends")) && args[4] != ""
	case "refresh-tencent-cluster-node-pools", "refresh-alibaba-cluster-node-pools", "refresh-huawei-cluster-node-pools",
		"refresh-tencent-cluster-workloads", "refresh-alibaba-cluster-workloads", "refresh-huawei-cluster-workloads":
		return len(args) == 5 && args[4] != ""
	case "refresh-tencent-dns-zone", "refresh-alibaba-dns-zone", "refresh-huawei-dns-zone",
		"refresh-tencent-bucket-retention", "refresh-alibaba-bucket-retention", "refresh-huawei-bucket-retention",
		"refresh-tencent-bucket-lifecycle", "refresh-alibaba-bucket-lifecycle", "refresh-huawei-bucket-lifecycle",
		"refresh-tencent-bucket-replication", "refresh-alibaba-bucket-replication", "refresh-huawei-bucket-replication",
		"refresh-tencent-bucket-acl", "refresh-alibaba-bucket-acl", "refresh-huawei-bucket-acl",
		"refresh-alibaba-bucket-public-access-block", "refresh-huawei-bucket-public-access-block",
		"refresh-tencent-bucket-versioning", "refresh-alibaba-bucket-versioning", "refresh-huawei-bucket-versioning",
		"refresh-tencent-bucket-encryption", "refresh-alibaba-bucket-encryption", "refresh-huawei-bucket-encryption":
		return len(args) == 4 && args[3] != ""
	case "idle-schedule":
		return len(args) == 6
	case "billing-import":
		return len(args) >= 9 && len(args) <= 8+billing.MaxParts
	case "billing-replay":
		return len(args) == 7
	case "billing-verify-close", "billing-verify-project-close":
		return len(args) == 2
	case "billing-source", "billing-allocation-replay":
		return len(args) == 8
	case "billing-pull", "billing-pull-status":
		return len(args) == 6
	case "billing-pull-replay", "billing-pull-evidence":
		return len(args) == 7
	case "billing-pull-source":
		return len(args) == 8
	case "billing-allocate":
		return len(args) == 9
	case "kvm", "operations", "audit", "catalog", "alerts", "console-grants", "billing", "governance", "cloud-accounts", "assets":
		return len(args) >= 2
	default:
		return false
	}
}
