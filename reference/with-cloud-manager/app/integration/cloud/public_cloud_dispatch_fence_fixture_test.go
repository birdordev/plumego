package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func seedFixtureOperationRollout(t *testing.T, db *sql.DB, account, region, action string) {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_account_operation_rollouts(tenant_id,account_id,revision,rules)
		VALUES ('tenant',$1,1,jsonb_build_array(jsonb_build_object('region',$2::text,'action',$3::text)))`,
		account, region, action)
}

func cloudDispatchFixtureTransport(t *testing.T, handler http.HandlerFunc) http.RoundTripper {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return cloudFixtureTransport{endpoint, server.Client().Transport}
}

func cloudDispatchFixtureConnector(config publiccloud.Config, transport http.RoundTripper) operations.ConnectBudgetedOperator {
	return func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		client, err := publiccloud.ConnectWithReadBudget(ctx, binding.Provider, config, transport, beforeRead)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client.InstanceOperator(), nil
	}
}

func assertFixtureDispatchBlockedAtSend(t *testing.T, db *sql.DB, id string, connect operations.ConnectBudgetedOperator,
	writes func() int32, invalidate func(context.Context) error,
) {
	t.Helper()
	var invalidated atomic.Bool
	store := operations.NewStore(db).WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return connect(ctx, binding, func(ctx context.Context, identityCheck bool) error {
			if err := beforeRead(ctx, identityCheck); err != nil {
				return err
			}
			var applying bool
			if err := db.QueryRowContext(ctx, `SELECT status='applying' FROM cmp_instance_operations WHERE operation_id=$1`, id).Scan(&applying); err != nil {
				return err
			}
			if applying && invalidated.CompareAndSwap(false, true) {
				return invalidate(ctx)
			}
			return nil
		})
	})
	worker, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		result <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return connect(ctx, binding, nil)
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-result:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(8 * time.Second):
			t.Error("操作 Worker 未能退出")
		}
	})
	pitrWait(t, "dispatch authorization rejection or provider write", func(ctx context.Context) (bool, error) {
		if writes() != 0 {
			t.Fatalf("适配器发出了应拦截的写请求，已注入派发后的授权变化=%t", invalidated.Load())
		}
		var failed bool
		err := db.QueryRowContext(ctx, `SELECT status='failed' FROM cmp_instance_operations WHERE operation_id=$1`, id).Scan(&failed)
		return failed, err
	})
	if !invalidated.Load() {
		t.Fatal("未在派发登记后触发权限变化")
	}
	assertFixtureDispatchBlocked(t, db, id, 0, writes)
}

func publicCloudDispatchFixtureConfig(f *vpcCreationFixture) publiccloud.Config {
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}}
	if f.vendor == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	return config
}

func openCloudDispatchFixture(t *testing.T) *sql.DB {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func approveAndAssertCloudWriteBlockedAtSend(t *testing.T, db *sql.DB, op operations.Operation, reviewer string,
	connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if _, err := operations.NewStore(db).Approve(t.Context(), reviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	assertFixtureDispatchBlockedAtSend(t, db, op.ID, connect, writes, func(ctx context.Context) error {
		switch op.Account {
		case provider.TencentCVM:
			_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
				WHERE (tenant_id,account_id)=('tenant',$1)`, op.Account)
			return err
		case provider.AlibabaECS:
			_, err := db.ExecContext(ctx, `UPDATE cmp_account_operation_rollouts SET revision=revision+1,rules='[]'
				WHERE (tenant_id,account_id)=('tenant',$1)`, op.Account)
			return err
		default:
			_, err := operations.NewStore(db).FreezeRecoveryDispatch(ctx, "fixture/late-cloud-write-freeze")
			return err
		}
	})
}

func assertCloudDispatchOutputMissing(t *testing.T, db *sql.DB, operationID, id string) {
	t.Helper()
	var clean bool
	err := db.QueryRowContext(t.Context(), `SELECT provider_resource_id='' AND NOT EXISTS (
		SELECT FROM cmp_inventory_objects WHERE external_id=$2
	) FROM cmp_network_intents WHERE operation_id=$1`, operationID, id).Scan(&clean)
	if err != nil || !clean {
		t.Fatalf("拦截后账本出现目标资产或回执 clean=%t err=%v", clean, err)
	}
}
