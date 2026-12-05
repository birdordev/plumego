package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceBackupCreationRejectsLateAuthorizationChanges(t *testing.T) {
	t.Run("tencent-database", func(t *testing.T) { runTencentDatabaseManualBackupCases(t, true) })
	t.Run("alibaba-database", func(t *testing.T) { runAlibabaDatabaseManualBackupCases(t, true) })
	t.Run("huawei-database", func(t *testing.T) { runHuaweiDatabaseManualBackupCases(t, true) })
	t.Run("tencent-cache", func(t *testing.T) { testTencentCacheBackupCreation(t, true) })
	t.Run("alibaba-cache", func(t *testing.T) { runAlibabaCacheBackupCreationCases(t, true) })
	t.Run("huawei-cache", func(t *testing.T) { testHuaweiCacheBackupCreation(t, true) })
}

func verifyDatabaseBackupWriteBlocked(t *testing.T, db *sql.DB, f *vpcCreationFixture, assetID string, transport http.RoundTripper, writes func() int32) {
	t.Helper()
	const action = "create-database-backup"
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitDatabaseBackup(t.Context(), recoveryActor, scope, action+"-send-guard", 1,
		operations.DatabaseBackupInput{Account: f.vendor, Region: f.region, AssetID: assetID})
	if err != nil {
		t.Fatal(err)
	}
	cfg := publicCloudDispatchFixtureConfig(f)
	cfg.AllowDatabaseBackup = true
	verifyBackupWriteBlocked(t, db, op, recoveryReviewer, cloudDispatchFixtureConnector(cfg, transport), writes)
}

func verifyCacheBackupWriteBlocked(t *testing.T, db *sql.DB, f *cacheRenameFixture, transport http.RoundTripper, writes func() int32) {
	t.Helper()
	const action = "create-cache-backup"
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitCacheBackup(t.Context(), cacheRenameActor, scope, action+"-send-guard", 1,
		operations.CacheBackupInput{Account: f.vendor, Region: f.region, AssetID: f.id})
	if err != nil {
		t.Fatal(err)
	}
	connector := func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return connectCacheBackupFixture(ctx, binding, f, transport, true, beforeRead)
	}
	verifyBackupWriteBlocked(t, db, op, cacheRenameReviewer, connector, writes)
}

func verifyBackupWriteBlocked(t *testing.T, db *sql.DB, op operations.Operation, reviewer string,
	connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	reservations := "cmp_database_rename_reservations"
	emptyReceipt := `SELECT backup_id IS NULL AND provider_backup_id='' AND provider_job_id='' AND backup_method=''
		FROM cmp_database_backup_intents WHERE operation_id=$1`
	if op.ResourceKind == provider.CacheInstance {
		reservations = "cmp_cache_rename_reservations"
		emptyReceipt = `SELECT backup_id IS NULL AND provider_variant='' AND cardinality(provider_job_ids)=0 AND cardinality(backup_file_ids)=0
			FROM cmp_cache_backup_intents WHERE operation_id=$1`
	}
	reservation := `SELECT EXISTS (SELECT FROM ` + reservations + ` WHERE operation_id=$1)`
	var reserved bool
	if err := db.QueryRowContext(t.Context(), reservation, op.ID).Scan(&reserved); err != nil || !reserved {
		t.Fatalf("备份受理后缺少源资产预留 reserved=%t err=%v", reserved, err)
	}
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, reviewer, connect, writes)
	if err := db.QueryRowContext(t.Context(), reservation, op.ID).Scan(&reserved); err != nil || reserved {
		t.Fatalf("被拦截后源资产预留未释放 reserved=%t err=%v", reserved, err)
	}
	var clean bool
	if err := db.QueryRowContext(t.Context(), emptyReceipt, op.ID).Scan(&clean); err != nil || !clean {
		t.Fatalf("被拦截的备份记录存在任务、文件或回执 clean=%t err=%v", clean, err)
	}
	assertSnapshotTombstone(t, db, op.AssetID, false)
}
