package cloudtest

import (
	"database/sql"
	"net/http"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceVolumeLifecycleRejectsLateAuthorizationChanges(t *testing.T) {
	t.Run("create/"+provider.TencentCVM, func(t *testing.T) {
		t.Parallel()
		verifyVolumeCreationBlockedAtSend(t)
	})
	t.Run("resize/"+provider.AlibabaECS, func(t *testing.T) {
		t.Parallel()
		verifyVolumeResizeBlockedAtSend(t)
	})
	t.Run("release/"+provider.HuaweiECS, func(t *testing.T) {
		t.Parallel()
		verifyVolumeReleaseBlockedAtSend(t)
	})
}

func verifyVolumeCreationBlockedAtSend(t *testing.T) {
	t.Helper()
	db := openVolumeDispatchFixture(t)
	f := &volumeCreationFixture{vpcCreationFixture: vpcCreationFixture{vendor: provider.TencentCVM, account: "100000000001", region: "ap-guangzhou"},
		zone: "ap-guangzhou-2", class: "CLOUD_SSD", firstID: "disk-first"}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region, volume: "fixture-source",
		id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), volumeCreateActor, volumeCreateReviewer)
	pitrExec(t, db, `WITH placement AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'zone',1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
	SELECT scope_id,$3,$3,'available',1 FROM placement`, f.vendor, f.region, f.zone)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, "create-volume")
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitVolumeCreation(t.Context(), volumeCreateActor, scope, "create-volume-final-guard",
		operations.VolumeCreationInput{Account: f.vendor, Region: f.region,
			VolumeSpec: provider.VolumeSpec{Name: volumeCreationName, Zone: f.zone, DiskType: f.class, SizeGiB: 40, Encrypted: true}})
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveVolume(t, w, r) })
	config := volumeDispatchFixtureConfig(&f.vpcCreationFixture)
	config.VolumeCreateMaxGiB = 100
	verifyVolumeWriteBlockedAtSend(t, db, op, volumeCreateReviewer, cloudDispatchFixtureConnector(config, transport), f.sends.Load)
	var recorded bool
	err = db.QueryRowContext(t.Context(), `SELECT provider_resource_id<>'' FROM cmp_network_intents WHERE operation_id=$1`, op.ID).Scan(&recorded)
	if err != nil || recorded {
		t.Fatalf("拦截后新建云盘账本出现厂商标识 recorded=%t err=%v", recorded, err)
	}
}

func verifyVolumeResizeBlockedAtSend(t *testing.T) {
	t.Helper()
	db := openVolumeDispatchFixture(t)
	f := &volumeResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
		id: "d-fixture", snapshot: "s-fixture", available: "Available", resizing: "Expanding"}
	seedVolumeLifecycleDisk(t, db, f, false)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, "resize-volume")
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitVolumeResize(t.Context(), volumeResizeActor, scope, "resize-volume-final-guard", 1,
		operations.VolumeResizeInput{Account: f.vendor, Region: f.region, AssetID: f.id, CurrentGiB: 60, TargetGiB: 100})
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveResize(t, w, r) })
	config := volumeDispatchFixtureConfig(&f.vpcCreationFixture)
	config.AllowVolumeResize = true
	verifyVolumeWriteBlockedAtSend(t, db, op, volumeResizeReviewer, cloudDispatchFixtureConnector(config, transport), f.sendCount.Load)
	assertVolumeLifecycleDiskRetained(t, db, f)
}

func verifyVolumeReleaseBlockedAtSend(t *testing.T) {
	t.Helper()
	db := openVolumeDispatchFixture(t)
	f := &volumeReleaseFixture{volumeResizeFixture: volumeResizeFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
		id:                 "30000000-0000-4000-8000-000000000010", snapshot: "40000000-0000-4000-8000-000000000010", available: "available",
	}}
	seedVolumeLifecycleDisk(t, db, &f.volumeResizeFixture, true)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, "release-volume")
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitVolumeRelease(t.Context(), volumeResizeActor, scope, "release-volume-final-guard", 1,
		operations.VolumeReleaseInput{Account: f.vendor, Region: f.region, AssetID: f.id, SizeGiB: 60, ConfirmAssetID: f.id})
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveRelease(t, w, r) })
	config := volumeDispatchFixtureConfig(&f.vpcCreationFixture)
	config.AllowVolumeRelease = true
	verifyVolumeWriteBlockedAtSend(t, db, op, volumeResizeReviewer, cloudDispatchFixtureConnector(config, transport), f.sendCount.Load)
	assertVolumeLifecycleDiskRetained(t, db, &f.volumeResizeFixture)
}

func volumeDispatchFixtureConfig(f *vpcCreationFixture) publiccloud.Config {
	config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}}
	if f.vendor == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	return config
}

func seedVolumeLifecycleDisk(t *testing.T, db *sql.DB, f *volumeResizeFixture, withoutSnapshot bool) {
	t.Helper()
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: f.id, id: f.snapshot, class: "standard"}, f.remoteIdentity(), volumeResizeActor, volumeResizeReviewer)
	pitrExec(t, db, `UPDATE cmp_inventory_objects SET status=$2,removed_at=NULL,
		volume_details='{"size_gib":60,"storage_class":"fixture-class","usage":"data","bootable":false}'::jsonb WHERE external_id=$1`,
		f.id, f.available)
	if withoutSnapshot {
		pitrExec(t, db, `UPDATE cmp_inventory_objects SET removed_at=now() WHERE external_id=$1`, f.snapshot)
	}
	f.size.Store(60)
}

func assertVolumeLifecycleDiskRetained(t *testing.T, db *sql.DB, f *volumeResizeFixture) {
	t.Helper()
	var alive bool
	err := db.QueryRowContext(t.Context(), `SELECT removed_at IS NULL AND (volume_details->>'size_gib')::integer=60
		FROM cmp_inventory_objects WHERE external_id=$1`, f.id).Scan(&alive)
	if err != nil || !alive || f.size.Load() != 60 {
		t.Fatalf("拦截后盘点状态或远端容量有变化 alive=%t size=%d err=%v", alive, f.size.Load(), err)
	}
}
