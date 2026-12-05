package cloudtest

import (
	"context"
	"database/sql"
	"testing"

	"with-cloud-manager/internal/operations"
)

func TestAcceptanceTencentSQLServerRecoveryRejectsLateChanges(t *testing.T) {
	for _, region := range []struct{ name, destination string }{{"same-region", ""}, {"cross-region", "ap-shanghai"}} {
		t.Run(region.name, func(t *testing.T) {
			for _, backup := range []struct {
				name                  string
				point, selected, file bool
			}{
				{name: "packaged-all"},
				{name: "packaged-selected", selected: true},
				{name: "file", selected: true, file: true},
				{name: "point-all", point: true},
				{name: "point-selected", point: true, selected: true},
			} {
				t.Run(backup.name, func(t *testing.T) {
					checkTencentSQLServerRecovery(t, sqlRecoveryScenario{
						point: backup.point, selected: backup.selected, file: backup.file,
						destinationRegion: region.destination, checkSendGuard: true,
					})
				})
			}
		})
	}
}

func verifySQLServerRecoveryWriteBlocked(t *testing.T, db *sql.DB, input operations.DatabaseRecoveryInput,
	id string, connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	assertFixtureDispatchBlockedAtSend(t, db, id, connect, writes, func(ctx context.Context) error {
		if input.DestinationRegion == "" {
			_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
				WHERE (tenant_id,account_id)=('tenant',$1)`, input.Account)
			return err
		}
		_, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
			SELECT s.tenant_id,s.scope_id,o.external_id,'other',2
			FROM cmp_inventory_objects o JOIN cmp_inventory_scopes s USING(scope_id)
			WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=('tenant',$1,$2,'database-instance',$3)`,
			input.Account, input.DestinationRegion, input.DestinationID)
		return err
	})
	var clean bool
	err := db.QueryRowContext(t.Context(), `SELECT provider_resource_id='' AND registered_scope_id IS NULL
		AND (SELECT count(*) FROM cmp_inventory_objects o JOIN cmp_inventory_scopes s USING(scope_id)
			WHERE (s.tenant_id,s.account_id,s.kind)=('tenant',$2,'database-instance')
			AND (o.external_id,s.region) IN (($3,$4),($5,$6))
			AND o.removed_at IS NULL AND o.deletion_confirmed_at IS NULL)=2
		FROM cmp_database_recovery_intents WHERE operation_id=$1`, id, input.Account,
		input.SourceID, input.Region, input.DestinationID, input.TargetRegion(input.Region)).Scan(&clean)
	if err != nil || !clean {
		t.Fatalf("被拦截的 SQL Server 恢复登记了厂商结果或影响了源、目标资产 clean=%t err=%v", clean, err)
	}
}
