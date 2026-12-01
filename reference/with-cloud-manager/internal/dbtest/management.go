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
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `ALTER TABLE `+table+` DISABLE TRIGGER cmp_enforce_management_takeover`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, statement, args...); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE `+table+` ENABLE TRIGGER cmp_enforce_management_takeover`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
