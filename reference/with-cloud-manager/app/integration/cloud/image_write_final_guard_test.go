package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const imageDispatchActor = "fixture-image-dispatch-operator-token"
const imageDispatchReviewer = "fixture-image-dispatch-reviewer-token"

func TestAcceptanceImageWritesRejectLateAuthorizationChanges(t *testing.T) {
	for _, action := range []string{"create-image", "delete-image"} {
		for _, f := range imageCreationFixtures() {
			t.Run(action+"/"+f.cloud.vendor, func(t *testing.T) {
				t.Parallel()
				verifyImageWriteBlockedAtSend(t, f, action)
			})
		}
	}
}

func verifyImageWriteBlockedAtSend(t *testing.T, f *cloudImageCreateFixture, action string) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	account := &f.cloud
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: account.vendor, region: account.region,
		volume: "unused-volume", id: "unused-snapshot", class: "standard"}, account.remoteIdentity(), imageDispatchActor, imageDispatchReviewer)
	seedFixtureOperationRollout(t, db, account.vendor, account.region, action)
	config := publicCloudDispatchFixtureConfig(account)
	scope, store := identity.Scope{Tenant: "tenant", Project: "project"}, operations.NewStore(db)
	var op operations.Operation
	var err error
	serve, writes := f.serve, f.writes.Load
	source := f.source
	if action == "create-image" {
		seedImageDispatchAsset(t, db, account, "instance", source, f.stopped)
		config.AllowImageCreation = true
		op, err = store.SubmitImageCreation(t.Context(), imageDispatchActor, scope, "create-image-send-fence", 1,
			operations.ImageCreation{Account: account.vendor, Region: account.region,
				ImageSpec: provider.ImageSpec{InstanceID: f.source, Name: fixtureCreatedImageName}})
	} else {
		source = f.image
		seedImageDispatchAsset(t, db, account, "image", source, f.ready)
		config.AllowImageDeletion = true
		deleter := &imageDeleteFixture{cloud: account, id: f.image, status: f.ready}
		serve, writes = deleter.serve, deleter.writes.Load
		op, err = store.SubmitImageDeletion(t.Context(), imageDispatchActor, scope, "delete-image-send-fence", 1,
			operations.ImageDeletion{Account: account.vendor, Region: account.region, AssetID: f.image})
	}
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "sts.tencentcloudapi.com", "sts.aliyuncs.com", "iam.myhuaweicloud.com":
			account.serve(t, w, r)
		default:
			if !serve(t, w, r) {
				t.Errorf("镜像夹具收到未预期的请求 method=%s host=%s path=%s", r.Method, r.Host, r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		}
	})
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, imageDispatchReviewer, cloudDispatchFixtureConnector(config, transport), writes)
	assertImageDispatchSourceRetained(t, db, source)
	if action == "create-image" {
		assertImageDispatchOutputMissing(t, db, op.ID, f.image)
		var released bool
		err = db.QueryRowContext(t.Context(), `SELECT NOT EXISTS (
			SELECT FROM cmp_instance_image_reservations WHERE operation_id=$1
		)`, op.ID).Scan(&released)
		if err != nil || !released {
			t.Fatalf("拦截后镜像创建预留仍存在 released=%t err=%v", released, err)
		}
	}
}

func seedImageDispatchAsset(t *testing.T, db *sql.DB, account *vpcCreationFixture, kind, id, state string) {
	t.Helper()
	pitrExec(t, db, `WITH scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,$3,1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,$4,$4,$5,1 FROM scope`, account.vendor, account.region, kind, id, state)
}

func assertImageDispatchSourceRetained(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var kept bool
	err := db.QueryRowContext(t.Context(), `SELECT removed_at IS NULL FROM cmp_inventory_objects WHERE external_id=$1`, id).Scan(&kept)
	if err != nil || !kept {
		t.Fatalf("拦截后源资产记录缺失 kept=%t err=%v", kept, err)
	}
}

func assertImageDispatchOutputMissing(t *testing.T, db *sql.DB, operationID, id string) {
	t.Helper()
	var clean bool
	err := db.QueryRowContext(t.Context(), `SELECT provider_resource_id='' AND NOT EXISTS (
		SELECT FROM cmp_inventory_objects WHERE external_id=$2
	) FROM cmp_network_intents WHERE operation_id=$1`, operationID, id).Scan(&clean)
	if err != nil || !clean {
		t.Fatalf("拦截后账本出现目标镜像 clean=%t err=%v", clean, err)
	}
}

func rotateImageDispatchCredential(ctx context.Context, db *sql.DB, account string) error {
	_, err := db.ExecContext(ctx, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE (tenant_id,account_id)=('tenant',$1)`, account)
	return err
}

func revokeImageDispatchRollout(ctx context.Context, db *sql.DB, account string) error {
	_, err := db.ExecContext(ctx, `UPDATE cmp_account_operation_rollouts SET revision=revision+1,rules='[]'
		WHERE (tenant_id,account_id)=('tenant',$1)`, account)
	return err
}
