package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceManagedRenamesRejectLateChanges(t *testing.T) {
	for _, f := range databaseRenameFixtures() {
		t.Run(f.id+"/authorization", func(t *testing.T) {
			t.Parallel()
			verifyDatabaseRenameGuard(t, f, false)
		})
	}
	for _, f := range cacheRenameFixtures() {
		t.Run(f.id+"/authorization", func(t *testing.T) {
			t.Parallel()
			verifyCacheRenameGuard(t, f, false)
		})
	}
	for _, f := range databaseRenameFixtures() {
		if f.product == provider.TencentPostgreSQL {
			t.Run(f.id+"/intent", func(t *testing.T) {
				t.Parallel()
				verifyDatabaseRenameGuard(t, f, true)
			})
		}
	}
	for _, f := range cacheRenameFixtures() {
		if f.product == provider.HuaweiDCS {
			t.Run(f.id+"/intent", func(t *testing.T) {
				t.Parallel()
				verifyCacheRenameGuard(t, f, true)
			})
		}
	}
}

func verifyDatabaseRenameGuard(t *testing.T, f *databaseRenameFixture, changeIntent bool) {
	t.Helper()
	db := dbtest.Open(t)
	seedDatabaseRename(t, db, f)
	const original, action = "original_name", "rename-database-instance"
	f.name.Store(original)
	f.pointRow = f.readTarget
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitDatabaseRename(t.Context(), databaseRenameActor, scope, action+"-send-guard", 1,
		operations.DatabaseRenameInput{Account: f.vendor, Region: f.region, AssetID: f.id, CurrentName: new(original), Name: "renamed_database"})
	if err != nil {
		t.Fatal(err)
	}
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	config.AllowDatabaseRename = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveRename(t, w, r) })
	verifyManagedRenameBlocked(t, db, op, databaseRenameReviewer, original, cloudDispatchFixtureConnector(config, transport), f.writes.Load, changeIntent)
}

func verifyCacheRenameGuard(t *testing.T, f *cacheRenameFixture, changeIntent bool) {
	t.Helper()
	db := dbtest.Open(t)
	seedCacheRename(t, db, f)
	const original, action = "original-name", "rename-cache-instance"
	f.name.Store(original)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitCacheRename(t.Context(), cacheRenameActor, scope, action+"-send-guard", 1,
		operations.CacheRenameInput{Account: f.vendor, Region: f.region, AssetID: f.id, CurrentName: new(original), Name: "renamed-cache"})
	if err != nil {
		t.Fatal(err)
	}
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	config.AllowCacheRename = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveRename(t, w, r) })
	verifyManagedRenameBlocked(t, db, op, cacheRenameReviewer, original, cloudDispatchFixtureConnector(config, transport), f.writes.Load, changeIntent)
}

func verifyManagedRenameBlocked(t *testing.T, db *sql.DB, op operations.Operation, reviewer, original string,
	connect operations.ConnectBudgetedOperator, writes func() int32, changeIntent bool,
) {
	t.Helper()
	reservations, intents := "cmp_database_rename_reservations", "cmp_database_rename_intents"
	if op.ResourceKind == provider.CacheInstance {
		reservations, intents = "cmp_cache_rename_reservations", "cmp_cache_rename_intents"
	}
	reservation := `SELECT EXISTS (SELECT FROM ` + reservations + ` WHERE operation_id=$1)`
	var reserved bool
	if err := db.QueryRowContext(t.Context(), reservation, op.ID).Scan(&reserved); err != nil || !reserved {
		t.Fatalf("改名受理后缺少预留 reserved=%t err=%v", reserved, err)
	}
	if changeIntent {
		scope := identity.Scope{Tenant: "tenant", Project: "project"}
		if _, err := operations.NewStore(db).Approve(t.Context(), reviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
		assertFixtureDispatchBlockedAtSend(t, db, op.ID, connect, writes, func(ctx context.Context) error {
			_, err := db.ExecContext(ctx, `UPDATE `+intents+` SET name='different_name' WHERE operation_id=$1`, op.ID)
			return err
		})
	} else {
		approveAndAssertCloudWriteBlockedAtSend(t, db, op, reviewer, connect, writes)
	}
	if err := db.QueryRowContext(t.Context(), reservation, op.ID).Scan(&reserved); err != nil || reserved {
		t.Fatalf("被拦截后改名预留未释放 reserved=%t err=%v", reserved, err)
	}
	var unchanged bool
	err := db.QueryRowContext(t.Context(), `SELECT name=$2 AND removed_at IS NULL AND deletion_confirmed_at IS NULL
		FROM cmp_inventory_objects WHERE external_id=$1`, op.AssetID, original).Scan(&unchanged)
	if err != nil || !unchanged {
		t.Fatalf("被拦截后资产名称或状态发生变化 unchanged=%t err=%v", unchanged, err)
	}
}
