package cloudtest

import (
	"context"
	"database/sql"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

type databaseRecoveryGuard uint8

const (
	recoveryNoGuard databaseRecoveryGuard = iota
	recoverySendGuard
	recoverySettlementGuard
)

func TestAcceptanceDatabaseRecoveryRejectsLateChanges(t *testing.T) {
	t.Run("tencent-mysql", func(t *testing.T) { runTencentDatabaseRecoveryCases(t, recoverySendGuard) })
	t.Run("tencent-postgresql", func(t *testing.T) { runTencentPostgresRecoveryCases(t, true) })
	t.Run("alibaba-rds", func(t *testing.T) { runAlibabaDatabaseRecoveryCases(t, recoverySendGuard) })
	t.Run("huawei-rds", func(t *testing.T) { runHuaweiDatabaseRecoveryCases(t, recoverySendGuard) })
}

func verifyDatabaseRecoveryWriteBlocked(t *testing.T, db *sql.DB, input operations.DatabaseRecoveryInput,
	connect operations.ConnectBudgetedOperator, writes func() int32, bindFixture func(string), changeIntent bool,
) {
	t.Helper()
	const action = "recover-database-instance"
	seedFixtureOperationRollout(t, db, input.Account, input.Region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	store := operations.NewStore(db)
	op, err := store.SubmitDatabaseRecovery(t.Context(), recoveryActor, scope, action+"-send-guard", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if bindFixture != nil {
		bindFixture(op.ID)
	}
	var reserved bool
	const reservation = `SELECT EXISTS (SELECT FROM cmp_database_rename_reservations WHERE operation_id=$1)`
	if err := db.QueryRowContext(t.Context(), reservation, op.ID).Scan(&reserved); err != nil || !reserved {
		t.Fatalf("恢复源实例缺少预留 reserved=%t err=%v", reserved, err)
	}
	if changeIntent {
		if _, err := store.Approve(t.Context(), recoveryReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
		assertFixtureDispatchBlockedAtSend(t, db, op.ID, connect, writes, func(ctx context.Context) error {
			_, err := db.ExecContext(ctx, `UPDATE cmp_database_recovery_intents
				SET spec=jsonb_set(spec,'{name}','"changed_recovery"') WHERE operation_id=$1`, op.ID)
			return err
		})
	} else {
		approveAndAssertCloudWriteBlockedAtSend(t, db, op, recoveryReviewer, connect, writes)
	}
	var clean bool
	err = db.QueryRowContext(t.Context(), `SELECT i.provider_resource_id='' AND i.registered_scope_id IS NULL
		AND NOT EXISTS (SELECT FROM cmp_database_rename_reservations WHERE operation_id=$1)
		AND EXISTS (SELECT FROM cmp_inventory_objects WHERE (scope_id,external_id)=(o.scope_id,o.external_id)
			AND removed_at IS NULL AND deletion_confirmed_at IS NULL)
		FROM cmp_database_recovery_intents i JOIN cmp_instance_operations o USING (operation_id) WHERE i.operation_id=$1`, op.ID).Scan(&clean)
	if err != nil || !clean {
		t.Fatalf("被拦截的恢复产生了目标登记、保留了预留或影响了源资产 clean=%t err=%v", clean, err)
	}
}
