package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceInstancePowerRejectsLateAuthorizationChanges(t *testing.T) {
	actions := map[string]string{provider.TencentCVM: "start", provider.AlibabaECS: "stop", provider.HuaweiECS: "reboot"}
	for _, target := range priorityRolloutTargets() {
		action := actions[target.provider]
		t.Run(target.provider+"/"+action, func(t *testing.T) {
			t.Parallel()
			testPowerAuthorizationAtSend(t, target, action, false)
		})
		if target.provider == provider.TencentCVM {
			t.Run(target.provider+"/correction", func(t *testing.T) {
				t.Parallel()
				testPowerAuthorizationAtSend(t, target, "start", true)
			})
		}
	}
}

func testPowerAuthorizationAtSend(t *testing.T, target rolloutPowerTarget, action string, correction bool) {
	t.Helper()
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	f := target.fixture()
	wasRunning := action != "start"
	f.running.Store(wasRunning)
	seedPowerDrillData(t, db, f, target.parked)
	seedRolloutManagementReviewer(t, db)
	seedInstanceOperationRollout(t, db, f.provider, f.region, action)
	pitrExec(t, db, `INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project',$1)`, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	store := operations.NewStore(db)
	var op operations.Operation
	var invalidate func(context.Context) error
	if correction {
		op, invalidate = submitFixtureCorrectionForSend(t, db, scope, f)
	} else {
		var err error
		op, err = store.Submit(ctx, pitrServiceToken, scope, "power-final-guard", 1,
			operations.Input{Account: f.provider, Region: f.region, AssetID: f.instance, Action: action})
		if err != nil {
			t.Fatal(err)
		}
		invalidate = func(ctx context.Context) error { return invalidatePowerAuthorization(ctx, db, op.Account, action) }
	}
	if _, err := store.Approve(ctx, managementReviewerToken, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	transport := instanceDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowInstancePower: true, AllowInstanceReboot: true}
	if f.provider == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = f.project, f.token
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = f.key, f.secret, f.session
	}
	var requested atomic.Int32
	connect := func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		client, err := publiccloud.ConnectWithReadBudget(ctx, binding.Provider, config, transport, beforeRead)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client.WithPowerExchangeObserver(f.region, f.instance, action, func(event publiccloud.PowerExchangeEvent) bool {
			if event.Kind == publiccloud.PowerWriteRequested {
				requested.Add(1)
			}
			return false
		}), nil
	}
	writes := func() int32 { return f.writes.Load() + f.reboots.Load() }
	assertInstanceDispatchBlockedAtSend(t, db, op.ID, connect, writes, invalidate)
	if requested.Load() != 0 || f.running.Load() != wasRunning {
		t.Fatal("拦截后仍记录出站见证或改变了远端电源状态")
	}
}

func submitFixtureCorrectionForSend(t *testing.T, db *sql.DB, scope identity.Scope, f *powerFixture) (operations.Operation, func(context.Context) error) {
	t.Helper()
	ctx := t.Context()
	pitrExec(t, db, `UPDATE cmp_memberships SET role='admin' WHERE principal_id='operator'`)
	target := inventory.InstancePowerTarget{Account: f.provider, Region: f.region, ID: f.instance}
	assets := inventory.NewStore(db)
	if _, err := assets.SetDesiredInstancePower(ctx, pitrServiceToken, scope, target, 0,
		inventory.DesiredPowerInput{State: "running", MaxAgeSeconds: 900, OwnershipRevision: 1}); err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `UPDATE cmp_inventory_objects AS o SET status=$2, observed_at=clock_timestamp()
		FROM cmp_inventory_scopes AS s WHERE o.scope_id=s.scope_id AND (s.account_id,o.external_id)=($1,$3)`,
		f.provider, provider.InstanceStoppedState(f.provider), f.instance)
	report, err := assets.DesiredInstancePower(ctx, pitrServiceToken, scope, target)
	if err != nil || report.Assessment != "drifted" {
		t.Fatalf("纠偏目标未产生预期偏差 assessment=%s err=%v", report.Assessment, err)
	}
	op, err := operations.NewStore(db).SubmitPowerCorrection(ctx, pitrServiceToken, scope, "correction-final-guard", 1,
		operations.PowerCorrectionInput{Account: f.provider, Region: f.region, AssetID: f.instance,
			DesiredRevision: report.Spec.Revision, DesiredState: report.Spec.State, ObservedAt: report.Observation.At})
	if err != nil {
		t.Fatal(err)
	}
	return op, func(ctx context.Context) error {
		_, err := assets.SetDesiredInstancePower(ctx, pitrServiceToken, scope, target, report.Spec.Revision,
			inventory.DesiredPowerInput{State: "unset", MaxAgeSeconds: 900, OwnershipRevision: 1})
		return err
	}
}

func invalidatePowerAuthorization(ctx context.Context, db *sql.DB, account, action string) error {
	switch action {
	case "start":
		_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
			WHERE (tenant_id,account_id)=('tenant',$1)`, account)
		return err
	case "stop":
		_, err := db.ExecContext(ctx, `UPDATE cmp_account_operation_rollouts SET revision=revision+1,rules='[]'
			WHERE (tenant_id,account_id)=('tenant',$1)`, account)
		return err
	default:
		_, err := operations.NewStore(db).FreezeRecoveryDispatch(ctx, "fixture/late-reboot-freeze")
		return err
	}
}
