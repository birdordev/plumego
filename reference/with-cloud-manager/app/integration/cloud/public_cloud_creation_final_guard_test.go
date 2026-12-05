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
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptancePriorityCreationRejectsLateAuthorizationChanges(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		t.Run(target.provider, func(t *testing.T) {
			t.Parallel()
			testLateCreationAuthorization(t, target)
		})
	}
}

func testLateCreationAuthorization(t *testing.T, target rolloutPowerTarget) {
	t.Helper()
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	fixture := seedLaunchRollout(t, db, target)
	pitrExec(t, db, `INSERT INTO cmp_account_operation_rollouts(tenant_id,account_id,revision,rules)
		VALUES ('tenant',$1,1,jsonb_build_array(jsonb_build_object('region',$2::text,'action','create')))`, target.provider, target.region)
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := store.SubmitCreation(ctx, pitrServiceToken, scope, "create-final-guard", operations.CreateInput{
		Account: target.provider, Region: target.region, InstanceSpec: fixture.spec,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, managementReviewerToken, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	fixture.persistedToken = func(ctx context.Context) (string, error) {
		var token string
		err := db.QueryRowContext(ctx, "SELECT launch_token FROM cmp_instance_launches WHERE operation_id=$1", op.ID).Scan(&token)
		return token, err
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, server.Client().Transport}
	profile := launchRolloutProfile(t, target, fixture.spec.Size)
	var invalidated atomic.Bool
	store = store.WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return cloud.ConnectPublicCloudOperatorWithReadBudget(ctx, binding, profile, transport, func(ctx context.Context, identityCheck bool) error {
			if err := beforeRead(ctx, identityCheck); err != nil {
				return err
			}
			var applying bool
			if err := db.QueryRowContext(ctx, `SELECT status='applying' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&applying); err != nil {
				return err
			}
			if applying && invalidated.CompareAndSwap(false, true) {
				return invalidateCreationAuthorization(ctx, db, target.provider)
			}
			return nil
		})
	})
	worker, cancel := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		result <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return cloud.ConnectPublicCloudOperator(ctx, binding, profile, transport)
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
			t.Error("创建 Worker 未能退出")
		}
	})
	pitrWait(t, "final creation authorization or provider write", func(ctx context.Context) (bool, error) {
		if fixture.writes.Load() != 0 {
			t.Fatal("派发后的权限变化已经生效，适配器仍发送了实例创建请求")
		}
		var failed bool
		err := db.QueryRowContext(ctx, `SELECT status='failed' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&failed)
		return failed, err
	})
	if !invalidated.Load() {
		t.Fatal("未在创建派发登记后触发权限变化")
	}
	assertFixtureDispatchBlocked(t, db, op.ID, 0, fixture.writes.Load)
	var released bool
	err = db.QueryRowContext(ctx, `SELECT released_at IS NOT NULL AND provider_instance_id=''
		FROM cmp_instance_launches WHERE operation_id=$1`, op.ID).Scan(&released)
	if err != nil || !released {
		t.Fatalf("创建配额释放和资源回执检查失败 released=%t err=%v", released, err)
	}
}

func invalidateCreationAuthorization(ctx context.Context, db *sql.DB, vendor string) error {
	switch vendor {
	case provider.TencentCVM:
		_, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','takeover-reviewer')`)
		return err
	case provider.AlibabaECS:
		_, err := operations.NewStore(db).FreezeRecoveryDispatch(ctx, "fixture/late-create-freeze")
		return err
	default:
		_, err := db.ExecContext(ctx, `UPDATE cmp_account_operation_rollouts SET revision=revision+1,rules='[]'
			WHERE (tenant_id,account_id)=('tenant',$1)`, vendor)
		return err
	}
}
