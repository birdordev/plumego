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

func TestAcceptanceImageCopyRejectsLateAuthorizationChanges(t *testing.T) {
	for _, fault := range []struct {
		vendor, side, change string
		invalidate           func(context.Context, *sql.DB, string) error
	}{
		{provider.TencentCVM, "source", "credential", rotateImageDispatchCredential},
		{provider.AlibabaECS, "destination", "rollout", revokeImageDispatchRollout},
		{provider.HuaweiECS, "source", "credential", rotateImageDispatchCredential},
		{provider.HuaweiECS, "destination", "credential", rotateImageDispatchCredential},
		{provider.HuaweiECS, "source", "rollout", revokeImageDispatchRollout},
		{provider.HuaweiECS, "destination", "rollout", revokeImageDispatchRollout},
	} {
		t.Run(fault.vendor+"/"+fault.side+"/"+fault.change, func(t *testing.T) {
			t.Parallel()
			for _, fixture := range imageCopyFixtures() {
				if fixture.cloud.vendor == fault.vendor {
					verifyImageCopyBlockedAtSend(t, fixture, fault.side, fault.invalidate)
					return
				}
			}
			t.Fatal("缺少对应厂商的复制夹具")
		})
	}
}

func verifyImageCopyBlockedAtSend(t *testing.T, f *imageCopyFixture, side string, invalidate func(context.Context, *sql.DB, string) error) {
	t.Helper()
	db, ctx := openCloudDispatchFixture(t), t.Context()
	destination, remoteIdentity := seedImageCopyFixture(t, db, f, imageDispatchActor, imageDispatchReviewer)
	cloud := &f.cloud
	input := operations.ImageCopy{Account: cloud.vendor, Region: cloud.region, DestinationAccount: destination,
		DestinationRegion: f.to, ImageCopySpec: provider.ImageCopySpec{ImageID: f.source, Name: copyImageName}}
	imageCopyRolloutEditor(t, pitrAPI(t, db), input)(true)
	scope, store := identity.Scope{Tenant: "tenant", Project: "project"}, operations.NewStore(db)
	op, err := store.SubmitImageCopy(ctx, imageDispatchActor, scope, "copy-image-send-fence", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, imageDispatchReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "sts.tencentcloudapi.com" || r.Host == "sts.aliyuncs.com" {
			cloud.serve(t, w, r)
			return
		}
		if !f.serve(t, w, r) {
			t.Errorf("镜像复制夹具收到未预期的请求 method=%s host=%s path=%s", r.Method, r.Host, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	account := input.Account
	if side == "destination" {
		account = input.DestinationAccount
	}
	assertFixtureDispatchBlockedAtSend(t, db, op.ID, imageCopyFixtureConnector(f, remoteIdentity, transport, func() bool { return true }),
		f.writes.Load, func(ctx context.Context) error { return invalidate(ctx, db, account) })
	assertImageDispatchSourceRetained(t, db, f.source)
	assertCloudDispatchOutputMissing(t, db, op.ID, f.target)
	var released bool
	err = db.QueryRowContext(ctx, `SELECT NOT EXISTS (
		SELECT FROM cmp_image_copy_reservations WHERE operation_id=$1
	)`, op.ID).Scan(&released)
	if err != nil || !released {
		t.Fatalf("拦截后镜像复制预留仍存在 released=%t err=%v", released, err)
	}
}
