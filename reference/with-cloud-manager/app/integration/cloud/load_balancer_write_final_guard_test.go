package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const lbRenameGuardAction = "rename-load-balancer"
const lbListenerGuardAction = "rename-load-balancer-listener"
const lbGroupGuardAction = "rename-load-balancer-target-group"
const lbAttachGuardAction = "attach-load-balancer-backend"
const lbDetachGuardAction = "detach-load-balancer-backend"
const lbWeightGuardAction = "set-load-balancer-backend-weight"

func TestAcceptanceLoadBalancerWritesRejectLateAuthorizationChanges(t *testing.T) {
	for _, action := range []string{lbRenameGuardAction, lbListenerGuardAction, lbGroupGuardAction} {
		for _, f := range loadBalancerGuardFixtures() {
			t.Run(f.product+"/"+action, func(t *testing.T) {
				t.Parallel()
				verifyLoadBalancerRenameGuard(t, &f.loadBalancerRenameFixture, action)
			})
		}
	}
	for _, action := range []string{lbAttachGuardAction, lbDetachGuardAction, lbWeightGuardAction} {
		for _, f := range loadBalancerGuardFixtures() {
			t.Run(f.product+"/"+action, func(t *testing.T) {
				t.Parallel()
				verifyLoadBalancerBackendGuard(t, f, action)
			})
		}
	}
}

func loadBalancerGuardFixtures() []*backendWeightFixture {
	return append(newPublicCloudBackendFixtures(), &backendWeightFixture{
		loadBalancerRenameFixture: loadBalancerRenameFixture{
			loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
				vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
				product:            "alibaba-clb", id: "lb-fixture", group: "rsp-fixture",
			},
		},
		member: "i-weight", other: "i-sibling",
	})
}

func verifyLoadBalancerRenameGuard(t *testing.T, f *loadBalancerRenameFixture, action string) {
	t.Helper()
	db := dbtest.Open(t)
	seedLoadBalancerConfiguration(t, db, &f.loadBalancerConfigurationFixture)
	f.name.Store("balancer")
	f.settled.Store(true)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	store := operations.NewStore(db)
	key := action + "-send-guard"
	input := operations.LoadBalancerRenameInput{Account: f.vendor, Region: f.region, AssetID: f.id, CurrentName: new("balancer"), Name: "north-edge"}
	var op operations.Operation
	var err error
	switch action {
	case lbRenameGuardAction:
		f.group = ""
		config.AllowLoadBalancerRename = true
		op, err = store.SubmitLoadBalancerRename(t.Context(), lbConfigurationActor, scope, key, 1, input)
	case lbListenerGuardAction:
		f.group = ""
		config.AllowLoadBalancerListenerRename = true
		listener := guardListener(t, f)
		writeLoadBalancerGuardConfiguration(t, db, &f.loadBalancerConfigurationFixture, false, func(provider.LoadBalancerConfigurationRequest) provider.LoadBalancerConfiguration {
			return provider.LoadBalancerConfiguration{Listeners: []provider.LoadBalancerListener{listener},
				TargetGroups: []provider.LoadBalancerTargetGroup{{ID: "group-one", Name: "backend"}}}
		})
		op, err = store.SubmitLoadBalancerListenerRename(t.Context(), lbConfigurationActor, scope, key, 1,
			operations.LoadBalancerListenerRenameInput{LoadBalancerRenameInput: input, ListenerID: f.listener})
	case lbGroupGuardAction:
		config.AllowLoadBalancerTargetGroupRename = true
		group := guardTargetGroup(&f.loadBalancerConfigurationFixture, "balancer")
		writeLoadBalancerGuardConfiguration(t, db, &f.loadBalancerConfigurationFixture, false, func(provider.LoadBalancerConfigurationRequest) provider.LoadBalancerConfiguration {
			return provider.LoadBalancerConfiguration{
				Listeners:    []provider.LoadBalancerListener{{ID: "fixture-listener", Name: "routing", Protocol: "TCP", Port: 443, TargetGroupIDs: []string{f.group}}},
				TargetGroups: []provider.LoadBalancerTargetGroup{group},
			}
		})
		op, err = store.SubmitLoadBalancerTargetGroupRename(t.Context(), lbConfigurationActor, scope, key, 1,
			operations.LoadBalancerTargetGroupRenameInput{LoadBalancerRenameInput: input, TargetGroupID: f.group})
	}
	if err != nil || op.ID == "" {
		t.Fatalf("负载均衡改名未受理 operation=%q err=%v", op.ID, err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveRename(t, w, r) })
	verifyLoadBalancerWriteBlockedAtSend(t, db, f.id, op, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
}

func guardListener(t *testing.T, f *loadBalancerRenameFixture) provider.LoadBalancerListener {
	t.Helper()
	switch f.product {
	case "tencent-clb":
		f.listener = "lbl-fixture"
	case "alibaba-clb":
		f.classicProtocol, f.listener = "TCP", f.id+".tcp.443"
	case "alibaba-alb":
		f.listener = "lsn-fixture"
	case "alibaba-nlb":
		f.listener = "lsn-fixture@443"
	case "huawei-elb":
		f.listener = lbConfigurationHuaweiListener
	default:
		t.Fatalf("缺少负载均衡监听器夹具 product=%q", f.product)
	}
	return provider.LoadBalancerListener{ID: f.listener, Name: "balancer", Protocol: "TCP", Port: 443, TargetGroupIDs: []string{"group-one"}}
}

func guardTargetGroup(f *loadBalancerConfigurationFixture, name string) provider.LoadBalancerTargetGroup {
	group := provider.LoadBalancerTargetGroup{ID: f.group, Name: name, Algorithm: "round-robin", Exclusive: true}
	if f.product == "alibaba-clb" {
		group.Kind, group.Exclusive = provider.LoadBalancerVirtualGroup, false
	}
	return group
}

func writeLoadBalancerGuardConfiguration(t *testing.T, db *sql.DB, f *loadBalancerConfigurationFixture, backends bool,
	data func(provider.LoadBalancerConfigurationRequest) provider.LoadBalancerConfiguration,
) {
	t.Helper()
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.LoadBalancer}
	request := provider.LoadBalancerConfigurationRequest{ID: f.id, IncludeBackends: backends}
	read := func(_ context.Context, _ provider.Scope, req provider.LoadBalancerConfigurationRequest) (provider.LoadBalancerConfiguration, error) {
		return data(req), nil
	}
	if err := inventory.NewStore(db).RefreshLoadBalancerConfiguration(t.Context(), key, request, 1, loadBalancerConfigurationReaderFunc(read)); err != nil {
		t.Fatal(err)
	}
}

func verifyLoadBalancerBackendGuard(t *testing.T, f *backendWeightFixture, action string) {
	t.Helper()
	db := dbtest.Open(t)
	seedLoadBalancerConfiguration(t, db, &f.loadBalancerConfigurationFixture)
	f.name.Store("group")
	f.settled.Store(true)
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	serve := f.serveWeight
	currentWeight := 20
	if action == lbDetachGuardAction {
		currentWeight = 0
	}
	f.weight.Store(int32(currentWeight))
	var sourceID, memberKey string
	if action == lbAttachGuardAction {
		attach := &backendAttachFixture{backendWeightFixture: f}
		f.removed.Store(true)
		serve = attach.serveAttach
		sourceID = attach.sourceInstanceID()
		seedPublicNetworkAsset(t, db, &f.vpcCreationFixture, provider.Instance,
			provider.Object{ID: sourceID, Name: "source instance", Status: "running"})
	}
	writeLoadBalancerGuardConfiguration(t, db, &f.loadBalancerConfigurationFixture, true, func(req provider.LoadBalancerConfigurationRequest) provider.LoadBalancerConfiguration {
		sibling := f.memberKey(req.BackendSecret, f.other, weightEndpointSibling)
		members := []provider.LoadBalancerBackendMember{{Key: sibling, GroupID: f.group, Port: weightEndpointPort, Weight: new(100), WeightEditable: true}}
		if action != lbAttachGuardAction {
			memberKey = f.memberKey(req.BackendSecret, f.member, weightEndpointMember)
			members = append(members, provider.LoadBalancerBackendMember{Key: memberKey, GroupID: f.group, Port: weightEndpointPort,
				Weight: &currentWeight, WeightEditable: true})
		}
		return provider.LoadBalancerConfiguration{TargetGroups: []provider.LoadBalancerTargetGroup{guardTargetGroup(&f.loadBalancerConfigurationFixture, "group")},
			Backends: &provider.LoadBalancerBackendSnapshot{Members: members}}
	})
	seedFixtureOperationRollout(t, db, f.vendor, f.region, action)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	store := operations.NewStore(db)
	key := action + "-send-guard"
	var op operations.Operation
	var err error
	switch action {
	case lbAttachGuardAction:
		config.AllowLoadBalancerBackendAttach = true
		op, err = store.SubmitLoadBalancerBackendAttach(t.Context(), lbConfigurationActor, scope, key, 1,
			operations.LoadBalancerBackendAttachInput{Account: f.vendor, Region: f.region, AssetID: f.id, TargetGroupID: f.group,
				InstanceID: sourceID, InstanceRevision: 1, Port: weightEndpointPort})
	case lbDetachGuardAction:
		config.AllowLoadBalancerBackendDetach = true
		op, err = store.SubmitLoadBalancerBackendDetach(t.Context(), lbConfigurationActor, scope, key, 1,
			operations.LoadBalancerBackendDetachInput{Account: f.vendor, Region: f.region, AssetID: f.id, TargetGroupID: f.group, MemberKey: memberKey, ConfirmDetach: true})
	case lbWeightGuardAction:
		config.AllowLoadBalancerBackendWeight = true
		op, err = store.SubmitLoadBalancerBackendWeight(t.Context(), lbConfigurationActor, scope, key, 1,
			operations.LoadBalancerBackendWeightInput{Account: f.vendor, Region: f.region, AssetID: f.id, TargetGroupID: f.group,
				MemberKey: memberKey, CurrentWeight: &currentWeight, Weight: new(60)})
	}
	if err != nil || op.ID == "" {
		t.Fatalf("负载均衡后端操作未受理 operation=%q err=%v", op.ID, err)
	}
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { serve(t, w, r) })
	verifyLoadBalancerWriteBlockedAtSend(t, db, f.id, op, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
}

func verifyLoadBalancerWriteBlockedAtSend(t *testing.T, db *sql.DB, assetID string, op operations.Operation,
	connect operations.ConnectBudgetedOperator, writes func() int32,
) {
	t.Helper()
	var name, snapshot string
	var reserved bool
	err := db.QueryRowContext(t.Context(), `SELECT o.name,COALESCE(to_jsonb(c)::text,''),
		EXISTS(SELECT FROM cmp_load_balancer_change_reservations WHERE operation_id=$2)
		FROM cmp_inventory_objects AS o LEFT JOIN cmp_load_balancer_configurations AS c USING(scope_id,external_id)
		WHERE o.external_id=$1`, assetID, op.ID).Scan(&name, &snapshot, &reserved)
	if err != nil || !reserved {
		t.Fatalf("负载均衡变更缺少预留 reserved=%t err=%v", reserved, err)
	}
	approveAndAssertCloudWriteBlockedAtSend(t, db, op, lbConfigurationReviewer, connect, writes)
	var unchanged bool
	err = db.QueryRowContext(t.Context(), `SELECT o.name=$2 AND COALESCE(to_jsonb(c)::text,'')=$3,
		EXISTS(SELECT FROM cmp_load_balancer_change_reservations WHERE operation_id=$4)
		FROM cmp_inventory_objects AS o LEFT JOIN cmp_load_balancer_configurations AS c USING(scope_id,external_id)
		WHERE o.external_id=$1`, assetID, name, snapshot, op.ID).Scan(&unchanged, &reserved)
	if err != nil || !unchanged || reserved {
		t.Fatalf("负载均衡资产快照或预留状态不符 unchanged=%t reserved=%t err=%v", unchanged, reserved, err)
	}
}
