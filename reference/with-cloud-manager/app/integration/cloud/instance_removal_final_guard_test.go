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
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceInstanceRemovalRejectsLateAuthorizationChanges(t *testing.T) {
	t.Run("retirement/"+provider.TencentCVM, func(t *testing.T) {
		t.Parallel()
		f, db := newRetirementFixture(), dbtest.Open(t)
		seedInstanceRetirement(t, db, f)
		transport := removalFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
		config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowInstanceRetirement: true,
			AccessKeyID: fixtureLaunchKey, AccessKeySecret: fixtureLaunchSecret, SecurityToken: fixtureLaunchSession}
		verifyBlockedRetirement(t, db, operations.InstanceRetirementInput{Account: f.vendor, Region: f.region,
			AssetID: retirementInstance, SystemDiskID: retirementDisk, ConfirmID: retirementInstance},
			removalFixtureConnector(config, transport), f.writes.Load)
	})
	for _, f := range priorityRetirementFixtures() {
		t.Run("retirement/"+f.vendor, func(t *testing.T) {
			t.Parallel()
			db := dbtest.Open(t)
			path, transport := preparePriorityRetirementFixture(t, db, f)
			connect := func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
				return cloud.ConnectPublicCloudOperatorWithReadBudget(ctx, binding, path, transport, beforeRead)
			}
			verifyBlockedRetirement(t, db, operations.InstanceRetirementInput{Account: f.vendor, Region: f.region,
				AssetID: f.instance, SystemDiskID: f.disk, ConfirmID: f.instance}, connect, f.writes.Load)
		})
	}
	for _, target := range priorityRolloutTargets() {
		if target.provider != provider.TencentCVM {
			t.Run("preserving-deletion/"+target.provider, func(t *testing.T) {
				t.Parallel()
				verifyBlockedPreservingDeletion(t, target)
			})
		}
	}
}

func verifyBlockedRetirement(t *testing.T, db *sql.DB, input operations.InstanceRetirementInput,
	connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	seedRemovalRollout(t, db, input.Account, input.Region, "retire-instance")
	op, err := operations.NewStore(db).SubmitInstanceRetirement(t.Context(), retirementRequester, scope, "retire-final-guard", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	verifyRemovalBlockedAtSend(t, db, op, connect, writes, []string{input.AssetID, input.SystemDiskID})
	var released bool
	if err := db.QueryRowContext(t.Context(), `SELECT NOT EXISTS
		(SELECT FROM cmp_instance_retirement_reservations WHERE operation_id=$1)`, op.ID).Scan(&released); err != nil || !released {
		t.Fatalf("拦截退役后预留仍存在 released=%t err=%v", released, err)
	}
}

func verifyBlockedPreservingDeletion(t *testing.T, target rolloutPowerTarget) {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	f := target.fixture()
	f.deletionLedger = db
	f.deletionMode.Store(deletionFixtureReady)
	disks := []string{"d-root", f.volumeID()}
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowInstanceDelete: true}
	remoteIdentity := f.account
	if f.provider == provider.HuaweiECS {
		disks = []string{f.volumeID(), secondHuaweiDeletionDisk}
		config.ProjectID, config.IAMToken = f.project, f.token
		remoteIdentity += ":" + f.project
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = f.key, f.secret, f.session
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.provider, region: f.region,
		volume: disks[0], id: "fixture-snapshot", class: "standard"}, remoteIdentity, retirementRequester, retirementReviewer)
	pitrExec(t, db, `UPDATE cmp_inventory_objects SET removed_at=NULL WHERE external_id=$1`, disks[0])
	pitrExec(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,$2,$2,'available',1 FROM cmp_inventory_scopes WHERE account_id=$1 AND kind='volume'`, f.provider, disks[1])
	pitrExec(t, db, `WITH instance_scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'instance',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,$3,$3,'stopped',1 FROM instance_scope`, f.provider, f.region, f.instance)
	seedRemovalRollout(t, db, f.provider, f.region, "delete")
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).Submit(t.Context(), retirementRequester, scope, "delete-final-guard", 1,
		operations.Input{Account: f.provider, Region: f.region, AssetID: f.instance, Action: "delete"})
	if err != nil {
		t.Fatal(err)
	}
	transport := removalFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	verifyRemovalBlockedAtSend(t, db, op, removalFixtureConnector(config, transport), f.deletionWrites.Load, append(disks, f.instance))
	var planRecorded bool
	err = db.QueryRowContext(t.Context(), `SELECT disk_ids=jsonb_build_array($2::text,$3::text) AND complete_rounds=0
		FROM cmp_instance_deletion_preservation WHERE operation_id=$1`, op.ID, disks[0], disks[1]).Scan(&planRecorded)
	if err != nil || !planRecorded {
		t.Fatalf("拦截后保盘计划无效 recorded=%t err=%v", planRecorded, err)
	}
}

func seedRemovalRollout(t *testing.T, db *sql.DB, account, region, action string) {
	t.Helper()
	pitrExec(t, db, `INSERT INTO cmp_account_operation_rollouts(tenant_id,account_id,revision,rules)
		VALUES ('tenant',$1,1,jsonb_build_array(jsonb_build_object('region',$2::text,'action',$3::text)))`,
		account, region, action)
}

func removalFixtureTransport(t *testing.T, handler http.HandlerFunc) http.RoundTripper {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return cloudFixtureTransport{endpoint, server.Client().Transport}
}

func removalFixtureConnector(config publiccloud.Config, transport http.RoundTripper) operations.ConnectBudgetedOperator {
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

func verifyRemovalBlockedAtSend(t *testing.T, db *sql.DB, op operations.Operation,
	connect operations.ConnectBudgetedOperator, writes func() int32, assets []string,
) {
	t.Helper()
	ctx, store := t.Context(), operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	if _, err := store.Approve(ctx, retirementReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	var invalidated atomic.Bool
	store = store.WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return connect(ctx, binding, func(ctx context.Context, identityCheck bool) error {
			if err := beforeRead(ctx, identityCheck); err != nil {
				return err
			}
			var applying bool
			if err := db.QueryRowContext(ctx, `SELECT status='applying' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&applying); err != nil {
				return err
			}
			if applying && invalidated.CompareAndSwap(false, true) {
				return invalidateRemovalAuthorization(ctx, db, binding.Provider, op.Account)
			}
			return nil
		})
	})
	worker, cancel := context.WithCancel(ctx)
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
			t.Error("删除或退役 Worker 未能退出")
		}
	})
	pitrWait(t, "removal authorization rejection or provider write", func(ctx context.Context) (bool, error) {
		if writes() != 0 {
			t.Fatal("派发后的权限变化已经生效，适配器仍发送了删除或退役请求")
		}
		var failed bool
		err := db.QueryRowContext(ctx, `SELECT status='failed' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&failed)
		return failed, err
	})
	if !invalidated.Load() {
		t.Fatal("未在派发登记后触发权限变化")
	}
	assertFixtureDispatchBlocked(t, db, op.ID, 0, writes)
	var kept int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_inventory_objects AS o
		JOIN cmp_inventory_scopes AS s USING(scope_id)
		WHERE (s.tenant_id,s.account_id,s.region)=('tenant',$1,$2)
		  AND o.external_id=ANY($3::text[]) AND o.removed_at IS NULL`, op.Account, op.Region, assets).Scan(&kept)
	if err != nil || kept != len(assets) {
		t.Fatalf("拦截后实例和云盘记录未全部保留 kept=%d want=%d err=%v", kept, len(assets), err)
	}
}

func invalidateRemovalAuthorization(ctx context.Context, db *sql.DB, vendor, account string) error {
	switch vendor {
	case provider.TencentCVM:
		_, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','reviewer')`)
		return err
	case provider.AlibabaECS:
		_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
			WHERE (tenant_id,account_id)=('tenant',$1)`, account)
		return err
	default:
		_, err := operations.NewStore(db).FreezeRecoveryDispatch(ctx, "fixture/late-removal-freeze")
		return err
	}
}
