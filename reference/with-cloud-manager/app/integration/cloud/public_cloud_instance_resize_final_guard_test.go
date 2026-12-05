package cloudtest

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePriorityResizeRejectsLateAuthorizationChanges(t *testing.T) {
	for _, tc := range []struct {
		vendor, account, region, asset, original, desired string
		change                                            func(context.Context, *sql.DB, string) error
	}{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", "ins-fixture", "S5.MEDIUM4", "S5.LARGE8",
			func(ctx context.Context, db *sql.DB, account string) error {
				_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
					WHERE (tenant_id,account_id)=('tenant',$1)`, account)
				return err
			}},
		{provider.AlibabaECS, "1000000000000002", "cn-hangzhou", "i-fixture", "ecs.g6.large", "ecs.g6.xlarge",
			func(ctx context.Context, db *sql.DB, _ string) error {
				_, err := operations.NewStore(db).FreezeRecoveryDispatch(ctx, "fixture/late-resize-freeze")
				return err
			}},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", "30000000-0000-4000-8000-000000000010", "c6.large.2", "c6.xlarge.2",
			func(ctx context.Context, db *sql.DB, account string) error {
				_, err := db.ExecContext(ctx, `UPDATE cmp_account_operation_rollouts SET revision=revision+1,rules='[]'
					WHERE (tenant_id,account_id)=('tenant',$1)`, account)
				return err
			}},
	} {
		t.Run(tc.vendor, func(t *testing.T) {
			t.Parallel()
			fixture := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: tc.vendor, account: tc.account, region: tc.region},
				id: tc.asset, original: tc.original, target: tc.desired}
			testLateResizeAuthorization(t, fixture, tc.change)
		})
	}
}

func testLateResizeAuthorization(t *testing.T, fixture *instanceResizeFixture, change func(context.Context, *sql.DB, string) error) {
	t.Helper()
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: fixture.vendor, region: fixture.region, volume: "seed-disk",
		id: "seed-snapshot", class: "standard"}, fixture.remoteIdentity(), instanceResizeActor, instanceResizeReviewer)
	pitrExec(t, db, `INSERT INTO cmp_account_operation_rollouts(tenant_id,account_id,revision,rules)
		VALUES ('tenant',$1,1,jsonb_build_array(jsonb_build_object('region',$2::text,'action','resize-instance')))`, fixture.vendor, fixture.region)
	connect := resizeFixtureConnector(t, fixture)
	client, err := connect(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	assets := inventory.NewStore(db)
	key := inventory.Key{Tenant: "tenant", Account: fixture.vendor, Region: fixture.region, Kind: provider.Instance}
	claim, err := assets.ClaimWithCredentialRevision(ctx, key, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, done, err := assets.ScanPage(ctx, claim, client); err != nil || !done {
		t.Fatalf("变配目标未完成盘点: %t %v", done, err)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := store.SubmitInstanceResize(ctx, instanceResizeActor, scope, "resize-final-guard", 1, operations.InstanceResizeInput{
		Account: fixture.vendor, Region: fixture.region, AssetID: fixture.id, CurrentType: fixture.original, TargetType: fixture.target,
		AcceptAutoStart: fixture.vendor == provider.TencentCVM,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, instanceResizeReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	var invalidated atomic.Bool
	store = store.WithDispatchRevision(instanceResizeWorkerRevision).WithReadBudgetConnector(func(ctx context.Context,
		_ identity.CloudAccountBinding, beforeRead func(context.Context, bool) error,
	) (provider.InstanceOperator, error) {
		client, err := connect(ctx, func(ctx context.Context, identityCheck bool) error {
			if err := beforeRead(ctx, identityCheck); err != nil {
				return err
			}
			var armed bool
			if err := db.QueryRowContext(ctx, `SELECT status='applying' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&armed); err != nil {
				return err
			}
			if armed && invalidated.CompareAndSwap(false, true) {
				return change(ctx, db, fixture.vendor)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return client.InstanceOperator(), nil
	})
	stopCtx, stop := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		result <- store.RunWorker(stopCtx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return client.InstanceOperator(), nil
		})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-result:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(8 * time.Second):
			t.Error("变配 Worker 未能退出")
		}
	})
	pitrWait(t, "final resize authorization or provider write", func(ctx context.Context) (bool, error) {
		if fixture.sends.Load() != 0 {
			t.Fatal("派发后的权限变化已经生效，适配器仍发送了变配请求")
		}
		var failed bool
		err := db.QueryRowContext(ctx, `SELECT status='failed' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&failed)
		return failed, err
	})
	if !invalidated.Load() {
		t.Fatal("未在派发登记后触发权限变化")
	}
	assertFixtureDispatchBlocked(t, db, op.ID, 0, fixture.sends.Load)
}
