package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceVolumeAttachmentRejectsLateAuthorizationChanges(t *testing.T) {
	for _, target := range priorityRolloutTargets() {
		for _, action := range []string{"attach-volume", "detach-volume"} {
			t.Run(target.provider+"/"+action, func(t *testing.T) {
				t.Parallel()
				verifyVolumeAttachmentBlockedAtSend(t, target, action)
			})
		}
	}
}

func verifyVolumeAttachmentBlockedAtSend(t *testing.T, target rolloutPowerTarget, action string) {
	t.Helper()
	db := openVolumeDispatchFixture(t)
	f := target.fixture()
	attached := action == "detach-volume"
	f.volumeAttached.Store(attached)
	seedPowerDrillData(t, db, f, target.parked)
	seedRolloutManagementReviewer(t, db)
	seedFixtureOperationRollout(t, db, f.provider, f.region, action)
	if !attached {
		pitrExec(t, db, `INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project','attach-volume')`)
	}
	seedVolumeRelationship(t, db, f, attached)

	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	input := operations.Input{Account: f.provider, Region: f.region, AssetID: f.instance, Action: action,
		VolumeID: f.volumeID(), VolumeRevision: 1, GuestUnmounted: attached}
	if f.provider == provider.HuaweiECS && !attached {
		input.Device = "/dev/sdf"
	}
	op, err := operations.NewStore(db).Submit(t.Context(), pitrServiceToken, scope, "volume-final-guard", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AllowVolumeChanges: true}
	if f.provider == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = f.project, f.token
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = f.key, f.secret, f.session
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	verifyVolumeWriteBlockedAtSend(t, db, op, managementReviewerToken, cloudDispatchFixtureConnector(config, transport), f.volumeWrites.Load)
	if f.volumeAttached.Load() != attached {
		t.Fatal("拦截后远端挂载关系发生改变")
	}
	var directions int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_inventory_objects AS o
		JOIN cmp_inventory_scopes AS s USING(scope_id)
		WHERE (s.tenant_id,s.account_id,s.region)=('tenant',$1,$2) AND
			((s.kind='instance' AND o.external_id=$3 AND o.links @>
				jsonb_build_array(jsonb_build_object('kind','volume','id',$4::text,'relation','uses_volume'))) OR
			 (s.kind='volume' AND o.external_id=$4 AND o.links @>
				jsonb_build_array(jsonb_build_object('kind','instance','id',$3::text,'relation','attached_to'))))`,
		f.provider, f.region, f.instance, f.volumeID()).Scan(&directions)
	want := 0
	if attached {
		want = 2
	}
	if err != nil || directions != want {
		t.Fatalf("拦截后盘点关系发生改变 directions=%d want=%d err=%v", directions, want, err)
	}
}

func seedVolumeRelationship(t *testing.T, db *sql.DB, f *powerFixture, attached bool) {
	t.Helper()
	pitrExec(t, db, `WITH target AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'volume',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,links,seen_generation)
	SELECT scope_id,$3,$3,CASE WHEN $5::boolean THEN 'in-use' ELSE 'available' END,
		CASE WHEN $5 THEN jsonb_build_array(jsonb_build_object('kind','instance','id',$4::text,'relation','attached_to'))
			ELSE '[]'::jsonb END,1 FROM target`, f.provider, f.region, f.volumeID(), f.instance, attached)
	if attached {
		pitrExec(t, db, `UPDATE cmp_inventory_objects AS o
			SET links=jsonb_build_array(jsonb_build_object('kind','volume','id',$4::text,'relation','uses_volume'))
			FROM cmp_inventory_scopes AS s WHERE o.scope_id=s.scope_id
				AND (s.account_id,s.region,s.kind,o.external_id)=($1,$2,'instance',$3)`,
			f.provider, f.region, f.instance, f.volumeID())
	}
}

func openVolumeDispatchFixture(t *testing.T) *sql.DB {
	t.Helper()
	db := dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func verifyVolumeWriteBlockedAtSend(t *testing.T, db *sql.DB, op operations.Operation, reviewer string,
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
			_, err := operations.NewStore(db).FreezeRecoveryDispatch(ctx, "fixture/late-volume-freeze")
			return err
		}
	})
}
