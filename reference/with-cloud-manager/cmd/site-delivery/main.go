package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, dst io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: site-delivery catalog|compose-preflight|compose-prepare|compose-offline-import|compose-plan|health|gateway-bootstrap|gateway-plan|gateway-check|gateway-serve-tls|certificate-import|certificate-self-sign|certificate-binding-plan|certificate-acme-plan|database-backup|database-restore-plan|mysql-backup|mysql-restore-plan|postgres-stream-backup|postgres-stream-restore-plan|postgres-pitr-prepare|postgres-pitr-plan|postgres-wal-archive|postgres-wal-health|mysql-pitr-prepare|mysql-pitr-plan|mysql-binlog-archive|mysql-binlog-health|cache-backup|cache-stage-restore|cache-aof-backup|cache-aof-export|cache-aof-import|cache-aof-prepare|cache-aof-stage-restore|cache-aof-restore-plan|clickhouse-backup|clickhouse-chain-backup|clickhouse-chain-stage-restore|clickhouse-keeper-plan|clickhouse-keeper-approval-plan|clickhouse-keeper-restore|clickhouse-stage-restore|clickhouse-shards-stage-restore|clickhouse-restore-plan|kubernetes-install-plan|static-pack|diagnose|backup-schedule-tick|protection-tick|protection-audit|native-lnmp-reclaim-tick|native-lnmp-reclaim-cancel|container-engine-id|container-status|container-plan|container-lifecycle-status|container-lifecycle-plan|podman-resources|podman-resource-plan|project-runtimes|project-runtime-install-plan|project-runtime-install|native-lnmp-prepare|native-lnmp-package-plan|native-lnmp-package-apply|native-lnmp-db-init|native-lnmp-db-plan|native-lnmp-db-apply|native-lnmp-db-observe|native-lnmp-provision-plan|native-lnmp-provision-apply|native-lnmp-provision-status|native-lnmp-release-plan|native-lnmp-release-apply|native-lnmp-operation-plan|project-prepare|project-release-plan|project-data-restore-stage|project-data-reclaim-plan|project-data-reclaim-apply|integrity-baseline|integrity-check|malware-scan|integrity-quarantine-plan|integrity-quarantine|integrity-quarantine-status|integrity-quarantine-export|firewall-inventory|firewall-preview|firewall-operation-plan|firewall-scan|firewall-apply|firewall-change-status|firewall-confirm|firewall-rollback|service-host-id|service-status|service-plan|files-list|files-publish-plan|workspace-list|workspace-read|workspace-edit|workspace-mkdir|workspace-trash|workspace-restore|workspace-batch|website-backup|website-restore|pvc-files-backup|pvc-files-fetch|pvc-files-restore|pvc-recovery-plan|site-recovery-point-record|native-lnmp-recovery-record|native-lnmp-recovery-stage|site-recovery-point-verify|site-recovery-point-retire|site-recovery-bundle-export|site-recovery-bundle-import|site-recovery-drill-plan|site-recovery-drill-report|panel-backup|panel-restore-stage|snapshot-upload|snapshot-fetch|snapshot-remote-list|snapshot-remote-verify|snapshot-remote-retention-plan|snapshot-remote-retention-apply|snapshot-discard-fetch|snapshot-repository-status|snapshot-retention-plan|snapshot-retention-apply")
	}
	out := json.NewEncoder(dst)
	if args[0] == "compose-offline-import" {
		return composeOfflineImportCommand(ctx, args[1:], out)
	}
	if args[0] == "static-pack" {
		return staticPackageCommand(args[1:], dst)
	}
	options := flag.NewFlagSet(args[0], flag.ContinueOnError)
	application := options.String("app", "", "approved application JSON")
	target := options.String("target", "", "private runtime target JSON")
	minFree := options.Uint64("min-free-bytes", 256<<20, "minimum free capacity for the bundle directory")
	root := options.String("root", "", "private versioned bundle directory")
	bundlePath := options.String("bundle", "", "approved bundle.json")
	action := options.String("action", "install", "install, start, stop, restart, recreate or rollback")
	panelBackup := options.String("panel-backup-profile", "", "private Cloud Manager backup profile")
	snapshotTransfer := options.String("snapshot-transfer", "", "private encrypted repository transfer profile")
	repository := options.String("repository", "", "private snapshot repository directory")
	backupID := options.String("backup-id", "", "new recovery bundle snapshot identifier")
	retirementSHA := options.String("retirement-sha256", "", "approved native site retirement digest")
	projectRegistry := options.String("project-registry", "", "private native project registry")
	projectReclaimSHA := options.String("project-reclaim-sha256", "", "approved project data reclamation digest")
	retentionSHA := options.String("retention-sha256", "", "approved retention plan digest")
	remoteRetention := options.String("remote-retention-policy", "", "private remote snapshot retention policy")
	manifestSHA := options.String("manifest-sha256", "", "verified snapshot or recovery point fingerprint")
	pvcFiles := options.String("pvc-files", "", "private Kubernetes PVC file transfer profile")
	websiteBackup := options.String("website-backup-profile", "", "private website backup profile")
	recoveryPoint := options.String("site-recovery-profile", "", "private site recovery point profile")
	destination := options.String("destination", "", "new restore directory")
	cache := options.String("cache", "", "private Redis or Valkey backup profile")
	receiptSHA := options.String("receipt-sha256", "", "independent AOF receipt fingerprint")
	cacheReceipt := options.String("cache-aof-receipt", "", "private offline AOF backup receipt")
	cacheAOF := options.String("cache-aof", "", "private Redis or Valkey AOF recovery profile")
	clickhouse := options.String("clickhouse", "", "private ClickHouse backup profile")
	clickhouseKeeperApproval := options.String("clickhouse-keeper-approval", "", "private ClickHouse Keeper approval profile")
	clickhouseKeeper := options.String("clickhouse-keeper", "", "private ClickHouse Keeper recovery topology")
	clickhouseRestore := options.String("clickhouse-restore", "", "private ClickHouse shard restore approval profile")
	clickhouseShards := options.String("clickhouse-shards", "", "private ClickHouse shard recovery profile")
	workspace := options.String("workspace", "", "private file workspace profile")
	batchPlan := options.String("batch-plan", "", "private workspace batch plan (copy, trash or restore)")
	relative := options.String("path", ".", "relative workspace path")
	after := options.String("after", "", "workspace directory cursor")
	revision := options.String("revision", "", "expected workspace file digest")
	editSource := options.String("edit-source", "", "prepared private UTF-8 file")
	files := options.String("files", "", "private site file publication profile")
	engineRuntime := options.String("engine-runtime", "docker", "container runtime for identity check")
	engineSocket := options.String("engine-socket", "", "private runtime socket path")
	podmanResources := options.String("podman-resources", "", "private managed Podman resource profile")
	resource := options.String("resource", "", "managed logical resource name")
	container := options.String("container", "", "private managed container profile")
	nativePackages := options.String("native-lnmp-packages", "", "private native LNMP package policy")
	nativeRelease := options.String("native-lnmp-release", "", "private native LNMP activation profile")
	nativeProvision := options.String("native-lnmp-provision", "", "private native LNMP provisioning profile")
	nativeProvisionPlan := options.String("native-lnmp-provision-plan", "", "private saved native LNMP provisioning plan")
	nativeDatabaseInit := options.String("native-lnmp-bootstrap", "", "private native LNMP database bootstrap profile")
	nativeLNMP := options.String("native-lnmp", "", "private native LNMP site profile")
	projectRuntime := options.String("project-runtime", "", "private native project runtime profile")
	runtimePlanSHA := options.String("runtime-plan-sha256", "", "approved runtime installation plan digest")
	project := options.String("project", "", "private native project profile")
	projectRelease := options.String("project-release", "", "private native project release profile")
	integrity := options.String("integrity", "", "private site integrity profile")
	malware := options.String("malware-profile", "", "private site ClamAV scan profile")
	quarantineApproval := options.String("quarantine-approval", "", "private approved quarantine profile")
	quarantine := options.String("quarantine-root", "", "private sibling directory for site quarantine")
	firewall := options.String("firewall", "", "private local nftables profile")
	firewallApproval := options.String("firewall-approval", "", "private managed firewall approval profile")
	firewallScan := options.String("firewall-scan-profile", "", "private firewall scan journal profile")
	firewallGuard := options.String("firewall-guard", "", "private nftables rollback timer profile")
	firewallState := options.String("firewall-state", "", "private managed firewall state directory")
	firewallPlan := options.String("firewall-plan-sha256", "", "approved firewall preview fingerprint")
	firewallApplied := options.String("firewall-applied-sha256", "", "confirmed firewall revision fingerprint")
	service := options.String("service", "", "private systemd service profile")
	schedule := options.String("schedule", "", "private site backup schedule")
	collector := options.String("collector", "", "private local collector configuration")
	name := options.String("name", "", "catalog application name")
	version := options.String("version", "", "catalog version")
	database := options.String("database", "", "private site database profile")
	pitr := options.String("pitr-profile", "", "private PostgreSQL point-in-time restore profile")
	walArchive := options.String("postgres-wal-profile", "", "private PostgreSQL WAL archiving profile")
	walFile := options.String("wal-file", "", "completed PostgreSQL WAL file name")
	walPSQL := options.String("postgres-wal-psql", "", "absolute path to the local psql executable")
	walSocket := options.String("postgres-wal-socket", "", "absolute PostgreSQL Unix socket directory")
	walPort := options.Int("postgres-wal-port", 5432, "PostgreSQL Unix socket port")
	walMaxBacklog := options.Duration("postgres-wal-max-backlog-age", 5*time.Minute, "maximum age of a pending PostgreSQL WAL file")
	mysqlArchive := options.String("mysql-binlog-profile", "", "private MySQL binary log archiving profile")
	mysqlArchiveStatus := options.String("mysql-binlog-status-directory", "", "owner-only MySQL archive status directory")
	mysqlArchiveMaxAge := options.Duration("mysql-binlog-max-status-age", 5*time.Minute, "maximum age of the last MySQL archive check")
	mysqlArchiveMaxBacklog := options.Duration("mysql-binlog-max-backlog-age", 5*time.Minute, "maximum duration of MySQL archive backlog")
	mysqlPITR := options.String("mysql-pitr-profile", "", "private MySQL binary log recovery profile")
	certificateValidity := options.Duration("minimum-cert-validity", 7*24*time.Hour, "minimum remaining HTTPS leaf certificate lifetime")
	certificate := options.String("certificate-profile", "", "private certificate import, self-signing, binding or ACME profile")
	gateway := options.String("gateway", "", "private Caddy gateway profile")
	id := options.String("id", "", "local operation identifier")
	if err := options.Parse(args[1:]); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	switch args[0] {
	case "catalog":
		return out.Encode(delivery.Catalog())
	case "panel-backup":
		manifest, err := delivery.BackupPanel(ctx, *panelBackup)
		if err != nil {
			return err
		}
		return out.Encode(manifest)
	case "panel-restore-stage":
		receipt, err := delivery.StagePanelRestore(ctx, *repository, *id, *manifestSHA, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "snapshot-upload", "snapshot-fetch", "snapshot-remote-list", "snapshot-remote-verify", "snapshot-discard-fetch":
		return snapshotTransferCommand(ctx, args[0], *snapshotTransfer, *manifestSHA, out)
	case "snapshot-remote-retention-plan", "snapshot-remote-retention-apply":
		return remoteSnapshotRetentionCommand(ctx, args[0], *snapshotTransfer, *remoteRetention, *retentionSHA, out)
	case "snapshot-repository-status", "snapshot-retention-plan", "snapshot-retention-apply":
		return snapshotRepositoryCommand(ctx, args[0], *repository, *retentionSHA, out)
	case "pvc-recovery-plan":
		return pvcRecoveryCommand(ctx, *pvcFiles, *id, out)
	case "pvc-files-fetch":
		receipt, err := delivery.FetchPVCFileBackup(ctx, *pvcFiles, *snapshotTransfer)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "pvc-files-backup", "pvc-files-restore":
		receipt, err := delivery.RunPVCFileTransfer(ctx, *pvcFiles, args[0] == "pvc-files-restore")
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "project-data-reclaim-plan":
		plan, err := delivery.PlanProjectDataReclaim(ctx, *projectRegistry, *repository, *name, *id, *manifestSHA)
		if err != nil {
			return err
		}
		return out.Encode(plan)
	case "project-data-reclaim-apply":
		plan, err := delivery.ApplyProjectDataReclaim(ctx, *projectRegistry, *repository, *name, *id, *manifestSHA, *projectReclaimSHA)
		if err != nil {
			return err
		}
		return out.Encode(plan)
	case "project-data-restore-stage":
		receipt, err := delivery.StageProjectDataRestore(ctx, *repository, *name, *id, *manifestSHA, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "website-backup", "website-restore":
		return websiteBackupCommand(ctx, args[0], *websiteBackup, *destination, out)
	case "native-lnmp-recovery-record", "native-lnmp-recovery-stage":
		return nativeLNMPRecoveryCommand(ctx, args[0], *recoveryPoint, *repository, *id, *manifestSHA, *destination, out)
	case "site-recovery-point-record", "site-recovery-point-verify", "site-recovery-point-retire":
		return siteRecoveryPointCommand(ctx, args[0], *recoveryPoint, *repository, *id, *manifestSHA, out)
	case "site-recovery-bundle-export":
		result, err := delivery.ExportSiteRecoveryBundle(ctx, *repository, *id, *manifestSHA, *backupID)
		if err != nil {
			return err
		}
		return out.Encode(result)
	case "site-recovery-bundle-import":
		result, err := delivery.ImportSiteRecoveryBundle(ctx, *repository, *id, *manifestSHA)
		if err != nil {
			return err
		}
		return out.Encode(result)
	case "site-recovery-drill-plan", "site-recovery-drill-report":
		return siteRecoveryDrillCommand(ctx, args[0], *recoveryPoint, *id, *manifestSHA, out)
	case "cache-backup", "cache-stage-restore":
		return cacheBackupCommand(ctx, args[0], *cache, *destination, out)
	case "mysql-binlog-archive", "mysql-binlog-health":
		return mysqlBinlogCommand(ctx, args[0], *mysqlArchive, *mysqlArchiveStatus,
			*mysqlArchiveMaxAge, *mysqlArchiveMaxBacklog, out)
	case "postgres-wal-health":
		health, err := delivery.ReadPostgresWALHealth(ctx, *walArchive, *walPSQL, *walSocket, *walPort, *walMaxBacklog)
		if err != nil {
			return err
		}
		return out.Encode(health)
	case "postgres-wal-archive":
		receipt, err := delivery.ArchivePostgresWAL(ctx, *walArchive, *walFile)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "cache-aof-restore-plan":
		return cacheAOFApprovalCommand(ctx, *cacheAOF, *id, out)
	case "cache-aof-export", "cache-aof-import":
		bundle := delivery.CacheAOFBundle{Repository: *repository, BackupID: *backupID, Name: *name, Receipt: *cacheReceipt, ReceiptSHA256: *receiptSHA}
		if args[0] == "cache-aof-export" {
			meta, err := bundle.Export(ctx, *root)
			if err != nil {
				return err
			}
			return out.Encode(meta)
		}
		receipt, err := bundle.Import(ctx, *manifestSHA, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "cache-aof-prepare":
		if *repository == "" || *cacheAOF == "" || *cacheReceipt == "" || *manifestSHA == "" || *destination == "" {
			return errors.New("cache-aof-prepare requires -cache-aof, -repository, -cache-aof-receipt, -manifest-sha256 and -destination")
		}
		prepared, err := delivery.PrepareCacheAOFProfile(ctx, *cacheAOF, *repository, *cacheReceipt, *manifestSHA, *destination)
		if err != nil {
			return err
		}
		return out.Encode(prepared)
	case "cache-aof-backup":
		receipt, err := delivery.BackupCacheAOF(ctx, *cacheAOF, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "cache-aof-stage-restore":
		receipt, err := delivery.StageCacheAOFRestore(ctx, *cacheAOF, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "clickhouse-chain-backup", "clickhouse-chain-stage-restore":
		return clickHouseChainCommand(ctx, args[0], *clickhouse, *destination, *manifestSHA, out)
	case "clickhouse-backup", "clickhouse-stage-restore":
		return clickHouseBackupCommand(ctx, args[0], *clickhouse, *destination, out)
	case "clickhouse-keeper-approval-plan":
		return clickHouseKeeperApprovalCommand(ctx, *clickhouseKeeperApproval, *id, out)
	case "clickhouse-keeper-plan", "clickhouse-keeper-restore":
		return clickHouseKeeperCommand(ctx, args[0], *clickhouseKeeper, *manifestSHA, out)
	case "clickhouse-restore-plan":
		return clickHouseRestoreApprovalCommand(ctx, *clickhouseRestore, *id, out)
	case "clickhouse-shards-stage-restore":
		receipt, err := delivery.StageClickHouseShardsRestore(ctx, *clickhouseShards, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "workspace-batch":
		return workspaceBatchCommand(ctx, *workspace, *batchPlan, out)
	case "workspace-list", "workspace-read", "workspace-edit", "workspace-mkdir", "workspace-trash", "workspace-restore":
		return workspaceCommand(ctx, args[0], *workspace, *relative, *after, *revision, *editSource, out)
	case "files-list", "files-publish-plan":
		return fileCommand(ctx, args[0], *files, *id, out)
	case "podman-resources", "podman-resource-plan":
		return podmanResourceCommand(ctx, args[0], *podmanResources, *action, *resource, *id, out)
	case "container-engine-id":
		identity, err := localruntime.NativeEngineIdentity(ctx, *engineRuntime, *engineSocket)
		if err != nil {
			return err
		}
		return out.Encode(map[string]string{"engine_id": identity})
	case "container-status", "container-plan":
		return nativeContainerCommand(ctx, args[0], *container, *action, *id, out)
	case "container-lifecycle-status", "container-lifecycle-plan":
		return containerLifecycleCommand(ctx, args[0], *container, *action, *id, out)
	case "certificate-import", "certificate-self-sign", "certificate-binding-plan", "certificate-acme-plan":
		return certificateCommand(ctx, args[0], *certificate, *destination, *id, out)
	case "native-lnmp-operation-plan":
		return nativeLNMPOperationPlan(ctx, *nativeRelease, *action, *id, out)
	case "native-lnmp-release-plan", "native-lnmp-release-apply":
		return nativeLNMPReleaseCommand(ctx, args[0], *nativeRelease, *manifestSHA, out)
	case "native-lnmp-provision-plan", "native-lnmp-provision-apply", "native-lnmp-provision-status":
		return nativeLNMPProvisionCommand(ctx, args[0], *nativeProvision, *nativeProvisionPlan, *id, *manifestSHA, out)
	case "native-lnmp-db-plan", "native-lnmp-db-apply", "native-lnmp-db-observe":
		return nativeLNMPDatabaseApprovalCommand(ctx, args[0], *nativeDatabaseInit, *id, *manifestSHA, out)
	case "native-lnmp-package-plan", "native-lnmp-package-apply", "native-lnmp-db-init":
		return nativeLNMPInstallCommand(ctx, args[0], *nativePackages, *nativeDatabaseInit, *manifestSHA, out)
	case "native-lnmp-prepare":
		receipt, err := delivery.PrepareNativeLNMP(ctx, *nativeLNMP, *destination)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "project-runtimes":
		return out.Encode(delivery.ProjectRuntimes())
	case "project-runtime-install-plan":
		if *id != "" {
			plan, err := localruntime.PlanNativeProjectRuntime(ctx, *projectRuntime)
			if err != nil {
				return err
			}
			return out.Encode(localruntime.OperationInput{ID: *id, Plan: plan})
		}
		plan, err := delivery.PlanProjectRuntimeInstall(ctx, *projectRuntime)
		if err != nil {
			return err
		}
		return out.Encode(plan)
	case "project-runtime-install":
		receipt, err := delivery.InstallProjectRuntime(ctx, *projectRuntime, *runtimePlanSHA)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "project-prepare":
		unit, err := delivery.PrepareProjectUnit(ctx, *project)
		if err != nil {
			return err
		}
		return out.Encode(unit)
	case "project-release-plan":
		if *id == "" {
			return errors.New("operation ID required")
		}
		plan, err := localruntime.PlanNativeProject(ctx, *projectRelease, *action)
		if err != nil {
			return err
		}
		return out.Encode(localruntime.OperationInput{ID: *id, Plan: plan})
	case "integrity-baseline":
		result, err := delivery.CaptureSiteIntegrity(ctx, *integrity)
		if err != nil {
			return err
		}
		return out.Encode(result)
	case "integrity-check":
		report, err := delivery.CheckSiteIntegrity(ctx, *integrity)
		return errors.Join(out.Encode(report), err)
	case "malware-scan":
		report, err := delivery.ScanSiteMalware(ctx, *malware)
		return errors.Join(out.Encode(report), err)
	case "integrity-quarantine-plan":
		plan, err := localruntime.PlanIntegrityQuarantine(ctx, *quarantineApproval, *id, *relative, *revision)
		if err != nil {
			return err
		}
		return out.Encode(plan)
	case "integrity-quarantine", "integrity-quarantine-status", "integrity-quarantine-export":
		return integrityQuarantineCommand(ctx, args[0], *integrity, *quarantine, *id, *relative, *revision, *destination, out)
	case "firewall-inventory", "firewall-preview":
		return firewallCommand(ctx, args[0], *firewall, out)
	case "firewall-operation-plan":
		if *id == "" {
			return errors.New("operation ID required")
		}
		plan, err := localruntime.PlanManagedFirewall(ctx, *firewallApproval)
		if err != nil {
			return err
		}
		return out.Encode(localruntime.OperationInput{ID: *id, Plan: plan})
	case "firewall-scan":
		report, err := delivery.ReadFirewallScan(ctx, *firewallScan)
		if err != nil {
			return err
		}
		return out.Encode(report)
	case "firewall-apply", "firewall-change-status", "firewall-confirm", "firewall-rollback":
		return firewallChangeCommand(ctx, args[0], *firewall, *firewallGuard, *firewallState, *id, *firewallPlan, *firewallApplied, out)
	case "service-host-id", "service-status", "service-plan":
		return serviceCommand(ctx, args[0], *service, *action, *id, out)
	case "diagnose":
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		report, err := delivery.DiagnoseSite(probeCtx, *bundlePath, *database)
		return errors.Join(out.Encode(report), err)
	case "protection-audit":
		audit, err := delivery.RunProtectionAudit(ctx, *schedule)
		return errors.Join(out.Encode(audit), err)
	case "protection-tick":
		tick, err := delivery.RunProtectionTick(ctx, *schedule, time.Now())
		return errors.Join(out.Encode(tick), err)
	case "native-lnmp-reclaim-tick":
		tick, err := delivery.RunNativeLNMPReclaimTick(ctx, *repository)
		return errors.Join(out.Encode(tick), err)
	case "native-lnmp-reclaim-cancel":
		receipt, err := delivery.CancelNativeLNMPReclaim(ctx, *repository, *id, *retirementSHA)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "backup-schedule-tick":
		snapshot, err := delivery.RunBackupSchedule(ctx, *schedule, time.Now())
		if err != nil {
			return err
		}
		return out.Encode(snapshot)
	case "kubernetes-install-plan":
		if *id == "" {
			return errors.New("operation ID required")
		}
		plan, err := localruntime.PlanKubernetesInstall(ctx, *collector, *name, *version)
		if err != nil {
			return err
		}
		return out.Encode(localruntime.OperationInput{ID: *id, Plan: plan})
	case "database-backup", "database-restore-plan", "mysql-backup", "mysql-restore-plan", "postgres-stream-backup", "postgres-stream-restore-plan":
		return databaseCommand(ctx, args[0], *database, *id, out)
	case "postgres-pitr-plan":
		return postgresPITRPlanCommand(ctx, *pitr, *id, out)
	case "postgres-pitr-prepare":
		receipt, err := delivery.PreparePostgresPITR(ctx, *pitr)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "mysql-pitr-plan":
		return mysqlPITRPlanCommand(ctx, *mysqlPITR, *id, out)
	case "mysql-pitr-prepare":
		receipt, err := delivery.PrepareMySQLPITR(ctx, *mysqlPITR)
		if err != nil {
			return err
		}
		return out.Encode(receipt)
	case "gateway-serve-tls":
		return delivery.ServeGatewayTLSIngress(ctx, *gateway, dst)
	case "gateway-check":
		g, err := delivery.LoadGateway(*gateway)
		if err != nil {
			return err
		}
		probeCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		status, err := g.CheckTLS(probeCtx, *certificateValidity)
		return errors.Join(out.Encode(status), err)
	case "gateway-bootstrap", "gateway-plan":
		return gatewayCommand(ctx, args[0], *gateway, *id, out)
	case "compose-preflight":
		var t delivery.ComposeTarget
		if err := delivery.DecodeFile(*target, &t); err != nil {
			return err
		}
		result, err := localruntime.CheckComposeTarget(ctx, t, *root, *minFree)
		return errors.Join(out.Encode(result), err)
	case "compose-prepare":
		var app delivery.Application
		var t delivery.ComposeTarget
		if err := delivery.DecodeFile(*application, &app); err != nil {
			return err
		}
		if err := delivery.DecodeFile(*target, &t); err != nil {
			return err
		}
		b, err := delivery.PrepareCompose(app, t, *root)
		if err != nil {
			return err
		}
		return out.Encode(b)
	case "compose-plan", "health":
		b, err := delivery.ReadComposeBundle(*bundlePath)
		if err != nil {
			return err
		}
		if args[0] == "health" {
			status, err := delivery.CheckHealth(ctx, b)
			return errors.Join(out.Encode(status), err)
		}
		return composePlan(ctx, b, *action, *id, out)
	default:
		return errors.New("unknown site-delivery command")
	}
}

func composePlan(ctx context.Context, b delivery.ComposeBundle, action, id string, out *json.Encoder) error {
	if id == "" {
		return errors.New("operation ID required")
	}
	var stdout bytes.Buffer
	if err := localruntime.RunCompose(ctx, []string{"plan", b.Profile, b.Application.Name, action}, &stdout); err != nil {
		return err
	}
	var plan localruntime.ComposePlan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil {
		return err
	}
	return out.Encode(localruntime.OperationInput{ID: id, Plan: localruntime.OperationPlan{
		Kind: "compose", Target: plan.Project, Action: plan.Action, Version: plan.Version, SHA256: plan.PlanSHA256, ArtifactSHA256: plan.ArtifactDigest(),
	}})
}
