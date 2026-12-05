package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceCacheRecoveryRejectsLateAuthorizationChanges(t *testing.T) {
	t.Run("tencent-redis", func(t *testing.T) { testTencentCacheRecovery(t, true) })
	t.Run("alibaba-tair", func(t *testing.T) { runAlibabaCacheRecoveryCases(t, true) })
	t.Run("alibaba-classic", func(t *testing.T) { testAlibabaClassicCacheRecovery(t, true) })
	t.Run("huawei-dcs", func(t *testing.T) { runHuaweiCacheRecoveryCases(t, true) })
}

func verifyCacheRecoveryWriteBlocked(t *testing.T, db *sql.DB, input operations.CacheRecoveryInput,
	connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	const action = "recover-cache-instance"
	seedFixtureOperationRollout(t, db, input.Account, input.Region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	store := operations.NewStore(db)
	op, err := store.SubmitCacheRecovery(t.Context(), cacheRenameActor, scope, action+"-send-guard", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	count := 1
	if input.DestinationID != "" {
		count++
	}
	checkCacheRecoveryReservations(t, db, op.ID, count)
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, cacheRenameReviewer, connect, writes)
	checkCacheRecoveryReservations(t, db, op.ID, 0)
	var clean bool
	err = db.QueryRowContext(t.Context(), `SELECT NOT destination_consumed AND provider_resource_id='' AND registered_scope_id IS NULL
		AND EXISTS (SELECT FROM cmp_inventory_objects WHERE (scope_id,external_id)=(o.scope_id,o.external_id)
			AND removed_at IS NULL AND deletion_confirmed_at IS NULL)
		AND (destination_id='' OR EXISTS (SELECT FROM cmp_inventory_objects
			WHERE (scope_id,external_id)=(destination_scope_id,destination_id) AND removed_at IS NULL AND deletion_confirmed_at IS NULL))
		FROM cmp_cache_recovery_intents i JOIN cmp_instance_operations o USING (operation_id) WHERE i.operation_id=$1`, op.ID).Scan(&clean)
	if err != nil || !clean {
		t.Fatalf("被拦截的恢复消耗了目标、登记了新资产或影响了源资产 clean=%t err=%v", clean, err)
	}
	if input.DestinationID != "" {
		retry, err := store.SubmitCacheRecovery(t.Context(), cacheRenameActor, scope, action+"-fresh-request", 1, input)
		if err != nil {
			t.Fatalf("新申请无法重新预留目标: %v", err)
		}
		checkCacheRecoveryReservations(t, db, retry.ID, count)
		if _, err := store.CancelBeforeDispatch(t.Context(), cacheRenameActor, scope, retry.ID); err != nil {
			t.Fatal(err)
		}
	}
}
