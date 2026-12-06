package cloudtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const tencentTLSFixtureID = "pz-tls-fixture"

type tencentTLSPolicyFixture struct {
	loadBalancerConfigurationFixture
	binding, content                atomic.Value
	unavailable, dropReply, pending atomic.Bool
	writes                          atomic.Int32
}

func TestAcceptanceTencentLoadBalancerTLSBinding(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	f := &tencentTLSPolicyFixture{loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.TencentCVM, account: "100000000001", region: "ap-guangzhou"},
		product:            "tencent-clb", id: "lb-tls-fixture", listener: "lbl-tls-fixture",
	}}
	f.binding.Store("")
	const safeConfig = "ssl_protocols TLSv1.3 TLSv1.2; ssl_ciphers HIGH:!MD5;"
	f.content.Store(safeConfig)
	seedLoadBalancerConfiguration(t, db, &f.loadBalancerConfigurationFixture)
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.servePolicy(t, w, r) })
	profile := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	reader, err := publiccloud.Connect(ctx, f.vendor, profile, transport)
	if err != nil {
		t.Fatal(err)
	}
	store, inventoryStore := operations.NewStore(db), inventory.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	key := inventory.Key{Tenant: scope.Tenant, Account: f.vendor, Region: f.region, Kind: provider.LoadBalancer}
	query := inventory.LoadBalancerConfigurationQuery{Tenant: scope.Tenant, Project: scope.Project, Account: f.vendor, Region: f.region, ID: f.id}
	assertBinding := func(want string) {
		t.Helper()
		got, err := inventoryStore.ReadLoadBalancerConfiguration(ctx, lbConfigurationActor, query)
		if err != nil || got.TencentTLSConfigID == nil || *got.TencentTLSConfigID != want || len(got.Listeners) != 1 || got.Listeners[0].ID != f.listener {
			t.Fatalf("unexpected Tencent TLS snapshot: %+v %v", got, err)
		}
	}
	if err := inventoryStore.RefreshLoadBalancerConfiguration(ctx, key, provider.LoadBalancerConfigurationRequest{ID: f.id}, 1, reader); err != nil {
		t.Fatal(err)
	}
	assertBinding("")

	var enabled atomic.Bool
	worker, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			cfg := profile
			cfg.AllowLoadBalancerTLSPolicy = enabled.Load()
			client, err := publiccloud.Connect(ctx, binding.Provider, cfg, transport)
			if err != nil {
				return nil, err
			}
			if client.Identity() != binding.RemoteIdentity {
				return nil, identity.ErrForbidden
			}
			return client.InstanceOperator(), nil
		})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Tencent TLS worker did not stop")
		}
	})
	settings := &provider.TencentCLBTLSSettings{Protocols: "TLSv1.3 TLSv1.2", Ciphers: "HIGH:!MD5"}
	submit := func(key, current, next string) (operations.Operation, error) {
		return store.SubmitLoadBalancerTLSPolicy(ctx, lbConfigurationActor, scope, key, 1, operations.LoadBalancerTLSPolicyInput{
			Account: f.vendor, Region: f.region, AssetID: f.id, CurrentPolicy: current, Policy: next, TencentTLS: settings,
		})
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, lbConfigurationReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
		var topic string
		if err := db.QueryRowContext(ctx, "SELECT topic FROM cmp_operation_tasks WHERE id=$1", op.ID).Scan(&topic); err != nil || topic != "cmp.load-balancer.tencent-tls-binding.v1" {
			t.Fatalf("Tencent queue=%s %v", topic, err)
		}
	}
	wait := func(op operations.Operation, status string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, lbConfigurationActor, op.ID, status, true)
	}
	start := func(key, current, next string) operations.Operation {
		t.Helper()
		op, err := submit(key, current, next)
		if err != nil {
			t.Fatal(err)
		}
		approve(op)
		return op
	}
	if _, err := submit("replace", "pz-another", tencentTLSFixtureID); !errors.Is(err, operations.ErrInvalid) {
		t.Fatalf("atomic replacement unexpectedly admitted: %v", err)
	}
	if got := wait(start("disabled", "", tencentTLSFixtureID), "failed"); got.OutcomeReason != "load_balancer_tls_policy_disabled" || f.writes.Load() != 0 {
		t.Fatalf("disabled binding dispatched: %+v", got)
	}
	enabled.Store(true)
	f.content.Store(safeConfig + " client_max_body_size 8m;")
	if got := wait(start("non-tls-template", "", tencentTLSFixtureID), "failed"); got.OutcomeReason != "load_balancer_tls_policy_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatalf("non-TLS template dispatched: %+v", got)
	}
	f.content.Store("ssl_protocols TLSv1.3; ssl_ciphers HIGH:!MD5;")
	if got := wait(start("template-drift", "", tencentTLSFixtureID), "failed"); got.OutcomeReason != "load_balancer_tls_policy_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatalf("changed template dispatched: %+v", got)
	}
	f.content.Store(safeConfig)
	f.unavailable.Store(true)
	if got := wait(start("missing-https", "", tencentTLSFixtureID), "failed"); got.OutcomeReason != "load_balancer_tls_policy_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatalf("TLS binding dispatched without HTTPS: %+v", got)
	}
	f.unavailable.Store(false)
	bound, err := submit("bind", "", tencentTLSFixtureID)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := submit("bind", "", tencentTLSFixtureID); err != nil || replay.ID != bound.ID {
		t.Fatalf("TLS binding replay created another operation: %+v %v", replay, err)
	}
	approve(bound)
	got := wait(bound, "succeeded")
	if got.ProviderRequestID != fixtureLoadBalancerReceipt || got.LoadBalancerTLSPolicyIntent == nil || got.LoadBalancerTLSPolicyIntent.TencentTLS == nil ||
		got.LoadBalancerTLSPolicyIntent.TencentTLS.Protocols != "TLSv1.2 TLSv1.3" || got.LoadBalancerTLSPolicyIntent.ListenerID != "" || f.writes.Load() != 1 {
		t.Fatalf("binding did not retain reviewed instance settings: %+v", got)
	}
	assertBinding(tencentTLSFixtureID)
	verifyFixtureLoadBalancerTLSEvidence(t, db, got, profile, transport, true)
	if f.writes.Load() != 1 {
		t.Fatal("TLS release evidence sent a provider write")
	}
	f.dropReply.Store(true)
	unbound := start("unbind", tencentTLSFixtureID, "")
	if got := wait(unbound, "observing"); got.ProviderRequestID != "" {
		t.Fatalf("lost unbind reply retained a receipt: %+v", got)
	}
	waitPendingCloudObservation(t, db, unbound.ID)
	assertBinding(tencentTLSFixtureID)
	var queueState string
	var firstLease bool
	err = db.QueryRowContext(ctx, `SELECT q.state,t.first_lease_at IS NOT NULL FROM cmp_operation_queue_snapshot AS q
       JOIN cmp_operation_tasks AS t ON (t.tenant_id,t.id)=(q.tenant_id,q.operation_id) WHERE q.operation_id=$1`, unbound.ID).Scan(&queueState, &firstLease)
	if err != nil || queueState == "anomaly" || !firstLease {
		t.Fatalf("Tencent TLS task monitoring unavailable: %s %t %v", queueState, firstLease, err)
	}
	enabled.Store(false)
	f.pending.Store(false)
	wait(unbound, "succeeded")
	assertBinding("")
	if f.writes.Load() != 2 {
		t.Fatalf("Tencent TLS recovery replayed a write: %d", f.writes.Load())
	}

	enabled.Store(true)
	changed := start("changed-after-bind", "", tencentTLSFixtureID)
	wait(changed, "observing")
	waitPendingCloudObservation(t, db, changed.ID)
	f.content.Store("ssl_protocols TLSv1.3; ssl_ciphers HIGH:!MD5;")
	f.pending.Store(false)
	if got := wait(changed, "needs_review"); got.OutcomeReason != "load_balancer_tls_policy_requires_evidence" || f.writes.Load() != 3 {
		t.Fatalf("post-bind template change was not held for review: %+v", got)
	}
	assertBinding("")
}

func (f *tencentTLSPolicyFixture) servePolicy(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "sts.tencentcloudapi.com" {
		f.serve(t, w, r)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil || r.Method != http.MethodPost || r.Host != "clb.tencentcloudapi.com" || r.Header.Get("X-TC-Version") != "2018-03-17" ||
		r.Header.Get("X-TC-Region") != f.region || r.Header.Get("X-TC-Token") != fixtureLaunchSession || !validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) {
		t.Error("Tencent TLS fixture received an invalid signed request")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	assertFields := func(want map[string]any) bool {
		t.Helper()
		for k, v := range want {
			value, err := json.Marshal(v)
			if err != nil || string(fields[k]) != string(value) {
				t.Errorf("Tencent TLS request field %s=%s, want %s", k, fields[k], value)
				return false
			}
		}
		return true
	}
	reply := func(result any) { sendNetworkFixture(t, w, map[string]any{"Response": result}) }
	switch action := r.Header.Get("X-TC-Action"); action {
	case "DescribeLoadBalancers":
		if !assertFields(map[string]any{"LoadBalancerIds": []string{f.id}}) {
			break
		}
		status := 1
		if f.pending.Load() {
			status = 0
		}
		reply(map[string]any{"TotalCount": 1, "LoadBalancerSet": []map[string]any{{"LoadBalancerId": f.id, "Forward": 1, "Status": status, "ConfigId": f.binding.Load()}}})
		return
	case "DescribeListeners":
		if !assertFields(map[string]any{"LoadBalancerId": f.id}) {
			break
		}
		rows := []map[string]any{}
		if !f.unavailable.Load() {
			rows = append(rows, map[string]any{"ListenerId": f.listener, "Protocol": "HTTPS", "Port": 443})
		}
		reply(map[string]any{"TotalCount": len(rows), "Listeners": rows})
		return
	case "DescribeCustomizedConfigList":
		if !assertFields(map[string]any{"ConfigType": "CLB", "UconfigIds": []string{tencentTLSFixtureID}, "Limit": 2}) {
			break
		}
		reply(map[string]any{"TotalCount": 1, "ConfigList": []map[string]any{{"UconfigId": tencentTLSFixtureID, "ConfigType": "CLB", "ConfigContent": f.content.Load()}}})
		return
	case "SetCustomizedConfigForLoadBalancer":
		next, operation := tencentTLSFixtureID, "BIND"
		if f.binding.Load() != "" {
			next, operation = "", "UNBIND"
		}
		if len(fields) != 3 || !assertFields(map[string]any{"UconfigId": tencentTLSFixtureID, "LoadBalancerIds": []string{f.id}, "OperationType": operation}) {
			break
		}
		f.writes.Add(1)
		f.binding.Store(next)
		if f.dropReply.Load() {
			f.pending.Store(true)
			dropImageCreationReply(t, w)
			return
		}
		reply(map[string]string{"ConfigId": tencentTLSFixtureID, "RequestId": fixtureLoadBalancerReceipt})
		return
	default:
		t.Errorf("unexpected Tencent TLS action %q", action)
	}
	w.WriteHeader(http.StatusBadRequest)
}
