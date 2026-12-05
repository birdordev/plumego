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

const snapshotDispatchActor = "fixture-snapshot-dispatch-operator-token"
const snapshotDispatchReviewer = "fixture-snapshot-dispatch-reviewer-token"

func TestAcceptanceSnapshotWritesRejectLateAuthorizationChanges(t *testing.T) {
	for _, f := range snapshotCreationFixtures() {
		t.Run("create/"+f.vendor+f.mode, func(t *testing.T) {
			t.Parallel()
			verifySnapshotCreationBlockedAtSend(t, f)
		})
	}
	for _, source := range snapshotDeletionFixtures() {
		t.Run("delete/"+source.vendor+"/"+source.class, func(t *testing.T) {
			t.Parallel()
			verifySnapshotDeletionBlockedAtSend(t, source)
		})
	}
	for _, source := range snapshotDeletionFixtures() {
		t.Run("rollback/"+source.vendor+"/"+source.class, func(t *testing.T) {
			t.Parallel()
			verifySnapshotRollbackBlockedAtSend(t, source)
		})
	}
	for _, f := range snapshotRestoreFixtures() {
		t.Run("restore/"+f.source.vendor+"/"+f.source.class, func(t *testing.T) {
			t.Parallel()
			verifySnapshotRestoreBlockedAtSend(t, f)
		})
	}
}

func verifySnapshotCreationBlockedAtSend(t *testing.T, f *snapshotCreationFixture) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	account := &vpcCreationFixture{vendor: f.vendor, account: f.account, region: f.region}
	source := &snapshotDeletionFixture{vendor: f.vendor, region: f.region, volume: f.volume, id: "fixture-other-snapshot", class: "standard"}
	seedSnapshotDeletion(t, db, source, account.remoteIdentity(), snapshotDispatchActor, snapshotDispatchReviewer)
	pitrExec(t, db, `UPDATE cmp_inventory_objects SET removed_at=NULL WHERE external_id=$1`, f.volume)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, "create-snapshot")
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitSnapshotCreation(t.Context(), snapshotDispatchActor, scope, "snapshot-create-send-fence", 1,
		operations.SnapshotInput{Account: f.vendor, Region: f.region,
			SnapshotSpec: provider.SnapshotSpec{Name: fixtureSnapshotName, VolumeID: f.volume, AllowAttached: true}})
	if err != nil {
		t.Fatal(err)
	}
	config := publicCloudDispatchFixtureConfig(account)
	config.AllowSnapshotCreation, config.HuaweiSnapshotAPI = true, f.mode
	assertSnapshotDispatchBlockedAtSend(t, db, op, account, config, f.serve, f.writes.Load)
	assertSnapshotTombstone(t, db, f.volume, false)
	assertSnapshotOutputMissing(t, db, op.ID, f.id)
}

func verifySnapshotDeletionBlockedAtSend(t *testing.T, source *snapshotDeletionFixture) {
	t.Helper()
	db, scope, account, input := setupSnapshotDispatchFixture(t, source, "delete-snapshot")
	op, err := operations.NewStore(db).SubmitSnapshotDeletion(t.Context(), snapshotDispatchActor, scope, "snapshot-delete-send-fence", 1, input)
	if err != nil {
		t.Fatal(err)
	}
	config := publicCloudDispatchFixtureConfig(account)
	config.AllowSnapshotDeletion = true
	assertSnapshotDispatchBlockedAtSend(t, db, op, account, config, source.serve, source.writes.Load)
	assertSnapshotTombstone(t, db, source.id, false)
}

func verifySnapshotRollbackBlockedAtSend(t *testing.T, source *snapshotDeletionFixture) {
	t.Helper()
	db, scope, account, input := setupSnapshotDispatchFixture(t, source, "rollback-snapshot")
	pitrExec(t, db, `UPDATE cmp_inventory_objects SET removed_at=NULL WHERE external_id=$1`, source.volume)
	op, err := operations.NewStore(db).SubmitSnapshotRollback(t.Context(), snapshotDispatchActor, scope, "snapshot-rollback-send-fence", 1,
		operations.SnapshotRollback{SnapshotDeletion: input, ConfirmOverwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	f := newSnapshotRollbackFixture(source)
	config := publicCloudDispatchFixtureConfig(account)
	config.AllowSnapshotRollback = true
	assertSnapshotDispatchBlockedAtSend(t, db, op, account, config, f.serve, f.writes.Load)
	assertSnapshotTombstone(t, db, source.id, false)
	assertSnapshotTombstone(t, db, source.volume, false)
}

func verifySnapshotRestoreBlockedAtSend(t *testing.T, f *snapshotRestoreFixture) {
	t.Helper()
	source := &f.source
	db, scope, account, input := setupSnapshotDispatchFixture(t, source, "restore-snapshot")
	op, err := operations.NewStore(db).SubmitSnapshotRestore(t.Context(), snapshotDispatchActor, scope, "snapshot-restore-send-fence", 1,
		operations.SnapshotRestore{SnapshotDeletion: input, Name: fixtureRestoreName, Zone: f.zone,
			DiskType: f.diskType, SizeGiB: 40, Encrypted: f.encrypted})
	if err != nil {
		t.Fatal(err)
	}
	config := publicCloudDispatchFixtureConfig(account)
	config.SnapshotRestoreMaxGiB = 80
	assertSnapshotDispatchBlockedAtSend(t, db, op, account, config, f.serve, f.writes.Load)
	assertSnapshotTombstone(t, db, source.id, false)
	assertSnapshotOutputMissing(t, db, op.ID, f.id)
}

func setupSnapshotDispatchFixture(t *testing.T, source *snapshotDeletionFixture, action string) (*sql.DB, identity.Scope, *vpcCreationFixture, operations.SnapshotDeletion) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	account := &vpcCreationFixture{vendor: source.vendor, account: source.account, region: source.region, parent: source.volume}
	seedSnapshotDeletion(t, db, source, account.remoteIdentity(), snapshotDispatchActor, snapshotDispatchReviewer)
	seedFixtureOperationRollout(t, db, source.vendor, source.region, action)
	return db, scope, account, operations.SnapshotDeletion{Account: source.vendor, Region: source.region, AssetID: source.id, VolumeID: source.volume}
}

func assertSnapshotDispatchBlockedAtSend(t *testing.T, db *sql.DB, op operations.Operation, account *vpcCreationFixture,
	config publiccloud.Config, serve func(*testing.T, http.ResponseWriter, *http.Request) bool, writes func() int32,
) {
	t.Helper()
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "sts.tencentcloudapi.com", "sts.aliyuncs.com", "iam.myhuaweicloud.com":
			account.serve(t, w, r)
		default:
			if !serve(t, w, r) {
				t.Errorf("快照夹具收到未预期的请求 method=%s host=%s path=%s", r.Method, r.Host, r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		}
	})
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, snapshotDispatchReviewer,
		cloudDispatchFixtureConnector(config, transport), writes)
}

func assertSnapshotOutputMissing(t *testing.T, db *sql.DB, operationID, id string) {
	t.Helper()
	var clean bool
	err := db.QueryRowContext(t.Context(), `SELECT provider_resource_id='' AND NOT EXISTS (
		SELECT FROM cmp_inventory_objects WHERE external_id=$2
	) FROM cmp_network_intents WHERE operation_id=$1`, operationID, id).Scan(&clean)
	if err != nil || !clean {
		t.Fatalf("拦截后发现目标资产或回执 clean=%t err=%v", clean, err)
	}
}
