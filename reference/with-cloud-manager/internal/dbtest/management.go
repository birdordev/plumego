package dbtest

import (
	"database/sql"
	"testing"
)

// LegacyManagementMutation 为隔离测试注入旧版数据库状态，提交前恢复约束。
func LegacyManagementMutation(t *testing.T, db *sql.DB, table, statement string, args ...any) {
	t.Helper()
	switch table {
	case "cmp_asset_management_modes", "cmp_instance_power_management":
	default:
		t.Fatalf("unsupported management fixture table: %q", table)
	}
	legacyManagementMutation(t, db, table, "cmp_enforce_management_takeover", statement, args...)
}

// LegacyLaunchNetworkMutation 为隔离测试保留升级前可能存在的创建依赖状态。
func LegacyLaunchNetworkMutation(t *testing.T, db *sql.DB, statement string, args ...any) {
	t.Helper()
	legacyManagementMutation(t, db, "cmp_asset_management_modes", "cmp_guard_launch_network_policy", statement, args...)
}

func legacyManagementMutation(t *testing.T, db *sql.DB, table, trigger, statement string, args ...any) {
	t.Helper()
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `ALTER TABLE `+table+` DISABLE TRIGGER `+trigger); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, statement, args...); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE `+table+` ENABLE TRIGGER `+trigger); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
