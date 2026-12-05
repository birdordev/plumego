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
			t.Fatal("派发后的权限变化已经生效，适配器仍发送了写请求")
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
