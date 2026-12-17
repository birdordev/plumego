package routers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/podmonitor"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/kvm"
	"with-cloud-manager/internal/nativeconsole"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePostgresReadiness(t *testing.T) {
	db := dbtest.Open(t)
	app, err := NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	get := func(path string, wantStatus int, wantBody string) {
		t.Helper()
		w := httptest.NewRecorder()
		app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != wantStatus || !strings.Contains(w.Body.String(), wantBody) || strings.Contains(w.Body.String(), "cmp_migrations") {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
		}
	}
	get("/healthz", http.StatusOK, `"ok"`)
	get("/openapi.json", http.StatusOK, `"server_certificate_configured"`)
	get("/openapi.json", http.StatusOK, `"security_policy_editable"`)
	get("/openapi.json", http.StatusOK, `"tencent_tls_config_id"`)
	get("/openapi.json", http.StatusOK, `"setLoadBalancerTLSPolicy"`)
	get("/openapi.json", http.StatusOK, `"renameCacheInstance"`)
	get("/openapi.json", http.StatusOK, `"resizeVolume"`)
	get("/openapi.json", http.StatusOK, `"setBucketVersioning"`)
	get("/openapi.json", http.StatusOK, `"enableBucketEncryption"`)
	get("/openapi.json", http.StatusOK, `"enableBucketPublicAccessBlock"`)
	get("/openapi.json", http.StatusOK, "bucket_public_access_block_incomplete")
	get("/openapi.json", http.StatusOK, `"updateDNSRecord"`)
	get("/openapi.json", http.StatusOK, `"publishBillingAllocation"`)
	get("/openapi.json", http.StatusOK, `"listLocalComposeProjectOperations"`)
	get("/openapi.json", http.StatusOK, `"previewBillingAllocation"`)
	get("/openapi.json", http.StatusOK, `"getDatabaseBackups"`)
	get("/openapi.json", http.StatusOK, `"createDatabaseBackup"`)
	get("/openapi.json", http.StatusOK, `"getCacheBackups"`)
	get("/openapi.json", http.StatusOK, `"listCacheRecoverySources"`)
	get("/openapi.json", http.StatusOK, `"getDatabaseRestoreWindows"`)
	get("/openapi.json", http.StatusOK, `"recoverDatabaseInstance"`)
	get("/openapi.json", http.StatusOK, `"readInstanceResizeOptions"`)
	get("/openapi.json", http.StatusOK, `"refreshInstanceResizeOptions"`)
	get("/openapi.json", http.StatusOK, `"getInstancePowerManagement"`)
	get("/openapi.json", http.StatusOK, `"setInstancePowerManagement"`)
	get("/openapi.json", http.StatusOK, `"setVolumeManagement"`)
	get("/openapi.json", http.StatusOK, `"setNetworkManagement"`)
	get("/openapi.json", http.StatusOK, `"getAssetManagement"`)
	get("/openapi.json", http.StatusOK, `"setAssetManagement"`)
	get("/openapi.json", http.StatusOK, `"requestAssetManagementTakeover"`)
	get("/openapi.json", http.StatusOK, `"reviewAssetManagementTakeover"`)
	get("/openapi.json", http.StatusOK, `"listPendingManagementTakeovers"`)
	get("/openapi.json", http.StatusOK, `"listManagementTakeoverHistory"`)
	get("/openapi.json", http.StatusOK, `"getManagementTakeoverRecord"`)
	get("/openapi.json", http.StatusOK, `"createVolume"`)
	get("/openapi.json", http.StatusOK, `"releaseVolume"`)
	get("/openapi.json", http.StatusOK, `"listKVMHostFenceWork"`)
	get("/openapi.json", http.StatusOK, `"getKVMHostMaintenance"`)
	get("/openapi.json", http.StatusOK, `"requestKVMVMStart"`)
	get("/openapi.json", http.StatusOK, `"listKVMVMHistory"`)
	get("/openapi.json", http.StatusOK, `"reviewKVMColdMigration"`)
	get("/openapi.json", http.StatusOK, `"cancelKVMEvacuationPlan"`)
	get("/openapi.json", http.StatusOK, `"reportKVMHostImage"`)
	get("/openapi.json", http.StatusOK, `"registerKVMSharedStorage"`)
	get("/openapi.json", http.StatusOK, `"applyKVMLiveMigrationCommand"`)
	get("/openapi.json", http.StatusOK, `"applyKVMVolumeCleanupCommand"`)
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateServiceTokens(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := controller.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := identity.MigrateAccounts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateBrowserSessions(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := audit.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alerts.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := nativeconsole.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := billing.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := billing.MigrateBudgets(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := billing.MigrateProjectBudgets(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alerts.MigrateBucketProtection(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := billing.MigrateAllocations(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := billing.MigrateCostCenterBudgets(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := billing.MigratePulls(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateTagPolicies(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateIdleAnalysis(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateChangeTicketEvents(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateDatabaseRenameEvents(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateCacheRenameEvents(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBudget(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := kvm.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBareMetalPower(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBareMetalPXE(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateVolumeResize(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateVolumeCreation(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateVolumeRelease(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateInstanceResize(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateInstanceResizeOptions(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBucketVersioning(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateBucketEncryptionEnable(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDNSRecordUpdate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDNSCNAME(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDNSMX(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDNSTXT(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := billing.MigrateAllocationPublish(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := inventory.MigrateDatabaseBackups(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateDatabaseRestoreWindows(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := inventory.MigrateDatabaseProtection(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alerts.MigrateDatabaseProtection(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alerts.MigrateInstancePowerDrift(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDatabaseRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateBareMetalDeployments(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBareMetalReclaims(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBareMetalReclaimRecoveries(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateAccountWriteMode(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateTagPolicyAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alerts.MigrateOperationQueue(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateProjectMemberAdmin(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateProjectServiceAccounts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateIdentityInstall(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateHumanIdentityState(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := identity.MigrateTenantOrganizations(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := dbschema.Apply(t.Context(), db, dbschema.OperationAdmissionArchiveMigration); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateBucketACL(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateBucketPublicAccessBlock(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateCacheBackups(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteNodesMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteClaimsMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteServicesMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteIngressesMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteNamespacePoliciesMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteWorkloadPoliciesMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteNetworkPoliciesMigration); err != nil {
		t.Fatal(err)
	}
	if err := inventory.MigrateBucketReplication(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteStorageClassesMigration); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(t.Context(), db, controller.SiteVolumeSnapshotsMigration); err != nil {
		t.Fatal(err)
	}
	if err := inventory.MigrateBucketLifecycle(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := inventory.MigrateBucketRetention(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := inventory.MigrateCacheProtection(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateCacheBackupCreation(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateTencentCacheBackup(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateAlibabaCacheBackup(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateAlibabaCacheBackupCheckpoints(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateCacheRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateBucketPublicAccessBlockEnable(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("alert controller started before its migration")
	}
	if err := alerts.MigrateBucketPublicAccessBlockAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("alert controller started before the Redfish alert migration")
	}
	if err := alerts.MigrateBareMetalHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("alert controller started before the Kubernetes node alert migration")
	}
	if err := alerts.MigrateKubernetesNodeAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("alert controller started before the inventory resolution migration")
	}
	if err := alerts.MigrateInventoryResolution(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("alert controller started before the node condition migration")
	}
	if err := alerts.MigrateKubernetesNodeConditions(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("alert controller started before the storage health alert migration")
	}
	if err := alerts.MigrateBareMetalStorageHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("机箱健康告警迁移完成前，告警控制器应拒绝启动")
	}
	if err := alerts.MigrateBareMetalChassisHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("Deployment 告警迁移完成前，告警控制器应拒绝启动")
	}
	if err := alerts.MigrateKubernetesRolloutAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("Job 告警迁移完成前，告警控制器应拒绝启动")
	}
	if err := alerts.MigrateKubernetesJobAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("Job 失败证据迁移完成前，告警控制器应拒绝启动")
	}
	if err := inventory.MigrateKubernetesJobFailureObservations(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("温度告警迁移完成前，告警控制器应拒绝启动")
	}
	if err := alerts.MigrateBareMetalTemperatureHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("告警控制器必须等待对象桶数据防护告警迁移")
	}
	if err := alerts.MigrateBucketDataProtectionAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("告警控制器必须等待内存健康告警迁移")
	}
	if err := alerts.MigrateBareMetalMemoryHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alertservice.RunController(t.Context(), db); err == nil {
		t.Fatal("告警控制器必须等待处理器健康告警迁移")
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alerts.MigrateBareMetalProcessorHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDatabaseBackupCreation(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateAlibabaDatabaseBackup(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateTencentDatabaseBackup(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateRDSDatabaseBackupEngines(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateDatabaseRecoveryBackups(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateHuaweiDatabaseRecoveryEngines(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateTencentPostgresRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateAlibabaPostgresRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateAlibabaSQLServerRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateTencentSQLServerRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := operations.MigrateTencentSQLServerPointRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateTencentSQLServerSelectedRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateTencentSQLServerFileRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateTencentSQLServerRegionalRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateTencentSQLServerRegionalPointRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateTencentSQLServerRegionalFileRecovery(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateWorkloadOperations(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateDNSCAA(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateSecurityRuleIPv6(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := operations.MigrateLoadBalancerTLSPolicy(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := podmonitor.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateContainerAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alerts.MigrateNotificationGroups(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateWebsiteTrafficAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateFirewallScanAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateWebsiteCertificates(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateHostThresholdAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateMonitorFreshnessAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateWorkloadSourceAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateWebsiteTrafficSourceHealth(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateIntegrityAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateWebsiteTrafficDaily(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateWebsiteGatewayBlocks(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateWebsiteGatewayRules(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateFirewallScanCorrelation(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateFirewallCorrelationAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateSiteMalwareAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateGatewayReleasePreflight(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateHostDetailThresholdAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := podmonitor.MigrateThresholds(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateContainerThresholds(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateHostPressureThresholdAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateProtectionScheduleAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateHostIOThresholdAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateHostServiceRestartAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateWebsiteTrafficDiagnostics(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateMySQLArchiveAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigratePostgresWALAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := localruntime.MigrateRecoveryAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigratePodmanContainerMonitor(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateRecoveryOverdue(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateProtectionDiagnostics(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateArchiveDiagnostics(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := localruntime.MigrateRepositoryAlerts(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := alerts.MigrateMaintenance(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alerts.MigrateDeliveryRetries(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusOK, `"ready"`)
	for _, version := range []string{localruntime.ArchiveDiagnosticsMigration, localruntime.ProtectionDiagnosticsMigration, localruntime.RepositoryAlertsMigration, localruntime.WorkspaceUploadQueueMigration, localruntime.RecoveryOverdueMigration, kvm.HostFenceMigration, kvm.FencedVMRecoveryMigration, kvm.ColdMigrationVersion,
		alerts.BucketDataProtectionAlertsMigration, alerts.BareMetalMemoryHealthMigration, alerts.BareMetalProcessorHealthMigration,
		kvm.EvacuationMigration, kvm.AutomaticEvacuationMigration, kvm.EvacuationBatchMigration, kvm.EvacuationPlanMigration,
		kvm.HostImageMigration, kvm.SharedStorageMigration, kvm.LiveMigrationVersion, kvm.VolumeCleanupMigration, kvm.VMRestartMigration,
		inventory.InventoryCompletionMigration, inventory.InventoryRepeatCompletionMigration, inventory.InventoryRepeatWindowMigration,
		inventory.CMDBVisibilityRevisionMigration, inventory.InstanceDesiredPowerMigration,
		inventory.InstancePowerManagementMigration, inventory.InstanceManagementCoverageMigration,
		inventory.AssetManagementMigration, inventory.AssetManagementTakeoverMigration, inventory.PendingTakeoverQueueMigration, inventory.TakeoverHistoryMigration,
		inventory.TakeoverConstraintMigration,
		inventory.TagAssignmentRuleSetMigration, inventory.RemoteProjectBindingsMigration,
		audit.AssetAssignmentAuditMigration,
		identity.KubernetesSiteIdentityMigration,
		inventory.IdleResourceEvidenceMigration,
		operations.LaunchNetworkPolicyMigration,
		nativeconsole.ManagementBoundaryMigration,
		inventory.InstanceSearchTermsMigration,
		operations.PowerCorrectionMigration, operations.ApprovalDeadlineMigration, operations.ApprovalBatchMigration, operations.DispatchRevisionMigration, identity.AccountWriteModeMigration, controller.ScheduleConfigMigration,
		controller.AccountDispatchMigration, controller.TenantDispatchMigration, controller.DatabaseObservationScheduleMigration, operations.ObservationWorkerMigration,
		controller.WorkloadWatchDispatchMigration, controller.WorkloadWatchAccountDueMigration, controller.ScheduleFailureMigration, controller.SiteNodesMigration, controller.SiteClaimsMigration, controller.SiteServicesMigration, controller.SiteIngressesMigration, controller.SiteNamespacePoliciesMigration, controller.SiteWorkloadPoliciesMigration, controller.SiteNetworkPoliciesMigration, controller.SiteStorageClassesMigration, controller.SiteVolumeSnapshotsMigration,
		controller.VerifiedSuccessMigration, controller.VerifiedFailureMigration, controller.IdleReadCooldownMigration,
		operations.EffectIDMigration, operations.BareMetalReclaimTransferMigration, operations.TerminalEventTimeMigration, operations.RolloutCopyPairsMigration, operations.DeletionObservationMigration,
		operations.VolumeObservationMigration, operations.RetirementEvidenceMigration, operations.DeletionPreservationMigration,
		operations.TencentRetirementEvidenceMigration, operations.HuaweiDeletionPreservationMigration, operations.RecoveryFenceMigration, operations.RecoveryProofMigration,
		operations.ConsecutiveEvidenceMigration, operations.DNSCNAMEMigration, operations.DNSMXMigration, operations.DNSTXTMigration, operations.DNSCAAMigration, operations.SecurityRuleIPv6Migration, operations.WorkloadHPAPreflightEvidenceMigration,
		operations.WorkloadScaleAdmissionMigration, operations.WorkloadScaleZeroMigration, operations.WorkloadRestartMigration, operations.WorkloadRestartAdmissionMigration,
		operations.WorkloadOperationCooldownMigration, operations.KubernetesSiteRolloutMigration, operations.NodeSchedulingMigration,
		operations.CronJobSuspensionMigration, operations.LoadBalancerTLSPolicyMigration, operations.HuaweiLoadBalancerTLSPolicyMigration, operations.TencentLoadBalancerTLSPolicyMigration,
		operations.NodeDrainMigration, operations.NodeDrainAdmissionVersionMigration, operations.NodeDrainStorageMigration, operations.NodeSchedulingAdmissionVersionMigration, operations.RedfishPowerEvidenceMigration, operations.RedfishPXEEvidenceMigration,
		dbschema.OperationAdmissionSinksMigration, dbschema.OperationAdmissionArchiveMigration,
		alerts.BucketProtectionMigration, alerts.BucketPublicAccessBlockAlertsMigration, alerts.InstancePowerDriftMigration, alerts.BareMetalHealthMigration, alerts.KubernetesNodeAlertsMigration, alerts.InventoryResolutionMigration, alerts.KubernetesNodeConditionsMigration, alerts.BareMetalStorageHealthMigration, alerts.BareMetalChassisHealthMigration, alerts.KubernetesRolloutAlertsMigration, alerts.KubernetesJobAlertsMigration, inventory.KubernetesJobFailureObservationsMigration, alerts.BareMetalTemperatureHealthMigration, inventory.TagPolicyAlertsMigration, inventory.BucketReplicationMigration, inventory.BucketLifecycleMigration, inventory.BucketRetentionMigration, inventory.BucketACLMigration, inventory.BucketPublicAccessBlockMigration, inventory.CacheBackupsMigration, inventory.CacheProtectionMigration,
		operations.CacheBackupCreationMigration, operations.TencentCacheBackupMigration, operations.AlibabaCacheBackupMigration, operations.AlibabaCacheBackupCheckpointsMigration, operations.CacheRecoveryMigration, operations.AlibabaCacheRecoveryMigration, operations.HuaweiCacheRecoveryMigration, operations.AlibabaClassicCacheRecoveryMigration, operations.CacheRecoverySourcesMigration, operations.HuaweiClusterCacheRecoveryMigration, operations.BucketPublicAccessBlockEnableMigration, operations.DatabaseBackupCreationMigration, operations.AlibabaDatabaseBackupMigration, operations.TencentDatabaseBackupMigration, operations.RDSDatabaseBackupEnginesMigration, operations.DatabaseRecoveryBackupsMigration, operations.HuaweiDatabaseRecoveryEnginesMigration, operations.TencentPostgresRecoveryMigration, operations.AlibabaPostgresRecoveryMigration, operations.AlibabaSQLServerRecoveryMigration, operations.TencentSQLServerRecoveryMigration, operations.TencentSQLServerPointRecoveryMigration, operations.TencentSQLServerSelectedRecoveryMigration, operations.TencentSQLServerFileRecoveryMigration, operations.TencentSQLServerRegionalRecoveryMigration, operations.TencentSQLServerRegionalPointRecoveryMigration, operations.TencentSQLServerRegionalFileRecoveryMigration,
		operations.FirstLeaseMigration, operations.QueueSnapshotMigration, alerts.OperationQueueMigration, operations.QueueFindingsMigration,
		operations.ObservationQueueRepairMigration, operations.PowerObservationMigration, inventory.VolumeInventoryMigration, operations.VolumeResizeMigration, operations.VolumeCreationMigration, operations.VolumeReleaseMigration, inventory.InstanceTypeInventoryMigration, inventory.BareMetalInventoryMigration, operations.InstanceResizeMigration, inventory.InstanceResizeOptionsMigration, operations.BucketVersioningMigration, operations.BucketEncryptionEnableMigration, operations.DNSRecordUpdateMigration, billing.AllocationPublishMigration, inventory.DatabaseBackupsMigration, inventory.DatabaseRestoreWindowsMigration, operations.DatabaseRecoveryMigration, inventory.DatabaseProtectionMigration, alerts.DatabaseProtectionMigration,
		operations.InstanceResizeEvidenceMigration, operations.InstanceResizeAuditMigration, operations.InstanceResizeAlibabaTokenMigration,
		operations.InstanceResizeHuaweiTraceMigration,
		operations.BudgetMigration, operations.AccountCooldownMigration, operations.WorkerRotationMigration, operations.WorkerPoolsMigration,
		operations.DispatchBudgetMigration, controller.ReadBudgetMigration, controller.InventoryEventRefreshMigration,
		controller.RedfishDeliveryScanProofMigration, controller.RedfishPendingDeliveryIndexMigration,
		operations.ReadBudgetMigration, billing.ReadBudgetMigration, dbschema.CloudReadBudgetMigration, billing.PullCompletionMigration, billing.PullArchiveProfileMigration,
		nativeconsole.PriorityVNCGrantMigration, identity.ProjectMemberAdminMigration, identity.ProjectServiceAccountsMigration,
		identity.IdentityInstallMigration, identity.HumanIdentityStateMigration, identity.TenantProjectAdministrationMigration, identity.TenantOrganizationsMigration} {
		if _, err := db.ExecContext(t.Context(), "DELETE FROM cmp_migrations WHERE version=$1", version); err != nil {
			t.Fatal(err)
		}
		get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
		if _, err := db.ExecContext(t.Context(), "INSERT INTO cmp_migrations(version) VALUES ($1)", version); err != nil {
			t.Fatal(err)
		}
		get("/readyz", http.StatusOK, `"ready"`)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM cmp_migrations WHERE version IN ('0034_security_rule_outbox','0047_image_deletion_outbox')"); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if err := alerts.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusOK, `"ready"`)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM cmp_migrations WHERE version=$1", kvm.BootImageMigration); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	if _, err := db.ExecContext(t.Context(), "INSERT INTO cmp_migrations(version) VALUES ($1)", kvm.BootImageMigration); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusOK, `"ready"`)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.ExecContext(t.Context(), "SET default_transaction_read_only=on"); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
	get("/healthz", http.StatusOK, `"ok"`)
	if _, err := db.ExecContext(t.Context(), "RESET default_transaction_read_only"); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusOK, `"ready"`)
	if _, err := db.ExecContext(t.Context(), "DELETE FROM cmp_migrations WHERE version=$1", controller.RedfishScheduleMigration); err != nil {
		t.Fatal(err)
	}
	get("/readyz", http.StatusServiceUnavailable, "storage is unavailable")
}
