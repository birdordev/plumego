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

const networkDispatchActor = "fixture-network-dispatch-operator-token"
const networkDispatchReviewer = "fixture-network-dispatch-reviewer-token"

func TestAcceptanceNetworkWritesRejectLateAuthorizationChanges(t *testing.T) {
	for _, kind := range []provider.Kind{provider.Network, provider.Subnet} {
		for _, fixture := range networkCreationFixtures() {
			t.Run(fixture.vendor+"/create-"+string(kind), func(t *testing.T) {
				t.Parallel()
				verifyNetworkCreationBlockedAtSend(t, fixture, kind)
			})
		}
	}
	for _, fixture := range networkDeletionFixtures() {
		t.Run(fixture.cloud.vendor+"/delete-"+string(fixture.kind), func(t *testing.T) {
			t.Parallel()
			verifyNetworkDeletionBlockedAtSend(t, fixture)
		})
	}
}

func verifyNetworkCreationBlockedAtSend(t *testing.T, f *vpcCreationFixture, kind provider.Kind) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	seedNetworkDispatchAccount(t, db, f)
	f.kind = kind
	cidr, parentRevision := fixtureVPCCIDR, int64(0)
	if kind == provider.Subnet {
		f.useSubnet()
		cidr, parentRevision = fixtureSubnetCIDR, 1
		pitrExec(t, db, `WITH scope AS (
			INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
			VALUES ('tenant',$1,$2,'network',1,now()) RETURNING scope_id
		) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,$3,'parent','available',1 FROM scope`, f.vendor, f.region, f.parent)
	}
	action := "create-" + string(kind)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	pitrExec(t, db, `INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project',$1)`, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitNetworkCreation(t.Context(), networkDispatchActor, scope, action+"-send-fence",
		parentRevision, operations.NetworkInput{Account: f.vendor, Region: f.region, Kind: kind,
			NetworkSpec: provider.NetworkSpec{Name: fixtureVPCName, CIDR: cidr, Zone: f.zone, ParentID: f.parent}})
	if err != nil {
		t.Fatal(err)
	}
	f.token = func(ctx context.Context) (string, error) {
		var token string
		err := db.QueryRowContext(ctx, `SELECT launch_token FROM cmp_network_intents WHERE operation_id=$1`, op.ID).Scan(&token)
		return token, err
	}
	config := publicCloudDispatchFixtureConfig(f)
	config.AllowNetworkCreation = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
	assertCloudDispatchOutputMissing(t, db, op.ID, f.first)
	if kind == provider.Subnet {
		assertSnapshotTombstone(t, db, f.parent, false)
	}
}

func verifyNetworkDeletionBlockedAtSend(t *testing.T, f *networkDeleteFixture) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	seedNetworkDispatchAccount(t, db, &f.cloud)
	id, action := seedNetworkDeletionAssets(t, db, f)
	seedFixtureOperationRollout(t, db, f.cloud.vendor, f.cloud.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitNetworkDeletion(t.Context(), networkDispatchActor, scope, action+"-send-fence", 1,
		operations.NetworkDeletion{Account: f.cloud.vendor, Region: f.cloud.region, AssetID: id, Kind: f.kind})
	if err != nil {
		t.Fatal(err)
	}
	assertNetworkDeletionReservation(t, db, op.ID, true)
	config := publicCloudDispatchFixtureConfig(&f.cloud)
	config.AllowVPCDeletion, config.AllowSubnetDeletion = f.kind == provider.Network, f.kind == provider.Subnet
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
	assertNetworkDeletionReservation(t, db, op.ID, false)
	assertSnapshotTombstone(t, db, id, false)
	if f.kind == provider.Subnet {
		assertSnapshotTombstone(t, db, f.vpc, false)
	}
}

func seedNetworkDispatchAccount(t *testing.T, db *sql.DB, f *vpcCreationFixture) {
	t.Helper()
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: "unused-volume", id: "unused-snapshot", class: "standard"}, f.remoteIdentity(), networkDispatchActor, networkDispatchReviewer)
}

func assertNetworkDeletionReservation(t *testing.T, db *sql.DB, operationID string, want bool) {
	t.Helper()
	var present bool
	err := db.QueryRowContext(t.Context(), `SELECT EXISTS (
		SELECT FROM cmp_network_deletion_reservations WHERE operation_id=$1
	)`, operationID).Scan(&present)
	if err != nil || present != want {
		t.Fatalf("网络删除预留状态不符 present=%t want=%t err=%v", present, want, err)
	}
}
