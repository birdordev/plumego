package cloudtest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptancePublicNetworkWritesRejectLateAuthorizationChanges(t *testing.T) {
	for _, kind := range []provider.Kind{provider.SecurityGroup, provider.SecurityGroupRule, provider.ElasticIP} {
		for _, f := range networkCreationFixtures() {
			t.Run(f.vendor+"/create-"+string(kind), func(t *testing.T) {
				t.Parallel()
				verifyPublicNetworkCreationGuard(t, f, kind)
			})
		}
	}
	for _, f := range groupDeletionFixtures() {
		t.Run(f.cloud.vendor+"/delete-security-group", func(t *testing.T) {
			t.Parallel()
			verifySecurityGroupDeletionGuard(t, f)
		})
	}
	for _, f := range networkCreationFixtures() {
		t.Run(f.vendor+"/revoke-security-group-rule", func(t *testing.T) {
			t.Parallel()
			verifyRuleRevocationGuard(t, f)
		})
	}
	for _, action := range []string{"bind-elastic-ip", "unbind-elastic-ip", "release-elastic-ip"} {
		for _, f := range networkCreationFixtures() {
			t.Run(f.vendor+"/"+action, func(t *testing.T) {
				t.Parallel()
				verifyElasticIPChangeGuard(t, f, action)
			})
		}
	}
}

func verifyPublicNetworkCreationGuard(t *testing.T, f *vpcCreationFixture, kind provider.Kind) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	seedNetworkDispatchAccount(t, db, f)
	f.kind = kind
	config := publicCloudDispatchFixtureConfig(f)
	spec := provider.NetworkSpec{Name: fixtureVPCName}
	parentKind := provider.Network
	switch kind {
	case provider.SecurityGroup:
		f.useGroup()
		config.AllowSecurityGroupCreation = true
	case provider.SecurityGroupRule:
		f.useRule()
		rule := fixtureSecurityRule(fixtureFirstRuleCIDR)
		spec.Name, spec.Rule = "", &rule
		parentKind = provider.SecurityGroup
		config.AllowSecurityGroupRules = true
	case provider.ElasticIP:
		f.useElasticIP()
		spec.BandwidthMbps, spec.AddressPool = fixtureEIPBandwidth, f.addressPool
		config.ElasticIPBandwidthLimit, config.HuaweiElasticIPPool = fixtureEIPBandwidth, f.addressPool
	}
	var parentRevision int64
	if f.parent != "" {
		spec.ParentID, parentRevision = f.parent, 1
		seedPublicNetworkAsset(t, db, f, parentKind, provider.Object{ID: f.parent, Name: "parent", Status: "available"})
	}
	action := "create-" + string(kind)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	if kind == provider.SecurityGroup {
		pitrExec(t, db, `INSERT INTO cmp_instance_approval_rules VALUES ('tenant','project',$1)`, action)
	}
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitNetworkCreation(t.Context(), networkDispatchActor, scope, action+"-send-guard",
		parentRevision, operations.NetworkInput{Account: f.vendor, Region: f.region, Kind: kind, NetworkSpec: spec})
	if err != nil {
		t.Fatal(err)
	}
	f.token = networkGuardToken(db, op.ID)
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
	assertCloudDispatchOutputMissing(t, db, op.ID, f.first)
	if f.parent != "" {
		assertSnapshotTombstone(t, db, f.parent, false)
	}
}

func verifySecurityGroupDeletionGuard(t *testing.T, f *groupDeleteFixture) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	cloud := &f.cloud
	seedNetworkDispatchAccount(t, db, cloud)
	group := provider.Object{ID: f.id, Name: "test group", Status: "available"}
	if f.vpc != "" {
		seedPublicNetworkAsset(t, db, cloud, provider.Network, provider.Object{ID: f.vpc, Name: "parent VPC", Status: "available"})
		group.Links = []provider.Link{{Kind: provider.Network, ID: f.vpc, Relation: "in_network"}}
	}
	seedPublicNetworkAsset(t, db, cloud, provider.SecurityGroup, group)
	rule := provider.Object{ID: "fixture-group-rule", Name: "ingress tcp 443-443 192.0.2.0/24", Status: "available",
		Links: []provider.Link{{Kind: provider.SecurityGroup, ID: f.id, Relation: "in_security_group"}}}
	seedPublicNetworkAsset(t, db, cloud, provider.SecurityGroupRule, rule)
	const action = "delete-security-group"
	seedFixtureOperationRollout(t, db, cloud.vendor, cloud.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	confirm := true
	op, err := operations.NewStore(db).SubmitNetworkDeletion(t.Context(), networkDispatchActor, scope, action+"-send-guard", 1,
		operations.NetworkDeletion{Account: cloud.vendor, Region: cloud.region, AssetID: f.id, Kind: provider.SecurityGroup, ConfirmRuleRemoval: &confirm})
	if err != nil {
		t.Fatal(err)
	}
	assertNetworkDeletionReservation(t, db, op.ID, true)
	config := publicCloudDispatchFixtureConfig(cloud)
	config.AllowSecurityGroupDeletion = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
	assertNetworkDeletionReservation(t, db, op.ID, false)
	assertSnapshotTombstone(t, db, f.id, false)
	assertSnapshotTombstone(t, db, rule.ID, false)
}

func verifyRuleRevocationGuard(t *testing.T, f *vpcCreationFixture) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	seedNetworkDispatchAccount(t, db, f)
	f.kind = provider.SecurityGroupRule
	f.useRule()
	f.visible.Store(true)
	f.writes.Store(2)
	const token = "FixtureExistingRule2026"
	digest := sha256.Sum256([]byte(strings.Join([]string{fixtureVPCTag, f.vendor, f.remoteIdentity(), f.region, token}, "\x00")))
	marker := hex.EncodeToString(digest[:])
	f.marker.Store(&marker)
	config := publicCloudDispatchFixtureConfig(f)
	config.AllowSecurityRuleRevocation = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	client, err := publiccloud.Connect(t.Context(), f.vendor, config, transport)
	if err != nil {
		t.Fatal(err)
	}
	rule := fixtureSecurityRule(fixtureSecondRuleCIDR)
	target, err := client.FindCreatedNetwork(t.Context(),
		provider.Scope{Provider: f.vendor, Region: f.region, RemoteIdentity: f.remoteIdentity(), Kind: f.kind},
		provider.NetworkSpec{ParentID: f.parent, Rule: &rule}, token, "")
	if err != nil {
		t.Fatal(err)
	}
	seedPublicNetworkAsset(t, db, f, provider.SecurityGroup, provider.Object{ID: f.parent, Name: "parent", Status: "available"})
	seedPublicNetworkAsset(t, db, f, f.kind, target)
	const action = "revoke-security-group-rule"
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := operations.NewStore(db).SubmitSecurityRuleRevocation(t.Context(), networkDispatchActor, scope, action+"-send-guard", 1,
		operations.RuleRevocation{Account: f.vendor, Region: f.region, ParentID: f.parent, RuleID: target.ID})
	if err != nil {
		t.Fatal(err)
	}
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, cloudDispatchFixtureConnector(config, transport), f.revokes.Load)
	assertSnapshotTombstone(t, db, target.ID, false)
	assertSnapshotTombstone(t, db, f.parent, false)
}

func verifyElasticIPChangeGuard(t *testing.T, f *vpcCreationFixture, action string) {
	t.Helper()
	db := openCloudDispatchFixture(t)
	seedNetworkDispatchAccount(t, db, f)
	f.kind = provider.ElasticIP
	f.useElasticIP()
	config := publicCloudDispatchFixtureConfig(f)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	address := operations.ElasticIPRelease{Account: f.vendor, Region: f.region, AssetID: f.second, PublicAddress: fixtureAllocatedSecondIP}
	object := provider.Object{ID: f.second, Name: "public address", PublicAddresses: []string{address.PublicAddress}}
	unbinding, release := action == "unbind-elastic-ip", action == "release-elastic-ip"
	object.Status = fixtureElasticIPStatus(f.vendor, unbinding)
	b := f.binding
	if unbinding {
		object.Links = []provider.Link{{Kind: provider.Instance, ID: b.instance, Relation: "bound_to"}}
		b.bound.Store(true)
	}
	seedPublicNetworkAsset(t, db, f, f.kind, object)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	store := operations.NewStore(db)
	var op operations.Operation
	var err error
	writes := f.releases.Load
	if release {
		config.AllowElasticIPRelease = true
		f.releaseMode.Store(true)
		f.visible.Store(true)
		op, err = store.SubmitElasticIPRelease(t.Context(), networkDispatchActor, scope, action+"-send-guard", 1, address)
	} else {
		config.AllowElasticIPBinding = true
		b.running.Store(true)
		seedPublicNetworkAsset(t, db, f, provider.Instance, provider.Object{ID: b.instance, Name: "instance", Status: "running"})
		input := operations.ElasticIPBinding{ElasticIPRelease: address, InstanceID: b.instance, InstanceRevision: 1, PortID: b.port}
		submit := store.SubmitElasticIPBinding
		if unbinding {
			submit = store.SubmitElasticIPUnbinding
		}
		op, err = submit(t.Context(), networkDispatchActor, scope, action+"-send-guard", 1, input)
		writes = b.changes.Load
	}
	if err != nil {
		t.Fatal(err)
	}
	f.token = networkGuardToken(db, op.ID)
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) })
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, networkDispatchReviewer, cloudDispatchFixtureConnector(config, transport), writes)
	assertSnapshotTombstone(t, db, f.second, false)
	var unchanged bool
	err = db.QueryRowContext(t.Context(), `SELECT status=$2 AND
		(links @> jsonb_build_array(jsonb_build_object('kind','instance','id',$3::text,'relation','bound_to')))=$4
		FROM cmp_inventory_objects WHERE external_id=$1`, f.second, object.Status, b.instance, unbinding).Scan(&unchanged)
	if err != nil || !unchanged {
		t.Fatalf("弹性公网 IP 的状态或绑定发生变化 unchanged=%t err=%v", unchanged, err)
	}
}

func networkGuardToken(db *sql.DB, operationID string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		var token string
		err := db.QueryRowContext(ctx, `SELECT launch_token FROM cmp_network_intents WHERE operation_id=$1`, operationID).Scan(&token)
		return token, err
	}
}

func fixtureElasticIPStatus(vendor string, bound bool) string {
	switch vendor {
	case provider.TencentCVM:
		if bound {
			return "BIND"
		}
		return "UNBIND"
	case provider.AlibabaECS:
		if bound {
			return "InUse"
		}
		return "Available"
	default:
		if bound {
			return "ACTIVE"
		}
		return "DOWN"
	}
}

func seedPublicNetworkAsset(t *testing.T, db *sql.DB, f *vpcCreationFixture, kind provider.Kind, object provider.Object) {
	t.Helper()
	links, err := json.Marshal(append([]provider.Link{}, object.Links...))
	if err != nil {
		t.Fatal(err)
	}
	addresses, err := json.Marshal(append([]string{}, object.PublicAddresses...))
	if err != nil {
		t.Fatal(err)
	}
	pitrExec(t, db, `WITH scope AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,$3,1,now()) RETURNING scope_id
	) INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links,public_addresses)
	SELECT scope_id,$4,$5,$6,1,$7,$8 FROM scope`, f.vendor, f.region, kind, object.ID, object.Name, object.Status, links, addresses)
}
