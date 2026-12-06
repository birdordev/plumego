package cloudtest

import (
	"context"
	"encoding/json"
	"errors"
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

const (
	huaweiTLSPreset = "tls-1-2"
	huaweiTLSStrict = "tls-1-2-strict"
	huaweiTLSCustom = "99000000-0000-4000-8000-000000000001"
	huaweiTLSSecond = "99000000-0000-4000-8000-000000000002"
)

type huaweiListenerPolicyFixture struct {
	loadBalancerConfigurationFixture
	policy                                    atomic.Value
	shared, foreignPolicy, dropReply, pending atomic.Bool
	writes, customReads                       atomic.Int32
}

func TestAcceptanceHuaweiLoadBalancerTLSPolicy(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	f := &huaweiListenerPolicyFixture{loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
		product:            "huawei-elb", id: lbConfigurationHuaweiID, listener: lbConfigurationHuaweiListener,
	}}
	f.policy.Store(huaweiTLSPreset)
	seedLoadBalancerConfiguration(t, db, &f.loadBalancerConfigurationFixture)
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.servePolicy(t, w, r) })
	profile := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	client, err := publiccloud.Connect(ctx, f.vendor, profile, transport)
	if err != nil {
		t.Fatal(err)
	}
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	inventoryStore := inventory.NewStore(db)
	store := operations.NewStore(db)
	refresh := func() inventory.LoadBalancerConfiguration {
		t.Helper()
		key := inventory.Key{Tenant: scope.Tenant, Account: f.vendor, Region: f.region, Kind: provider.LoadBalancer}
		if err := inventoryStore.RefreshLoadBalancerConfiguration(ctx, key, provider.LoadBalancerConfigurationRequest{ID: f.id}, 1, client); err != nil {
			t.Fatal(err)
		}
		return readHuaweiTLSFixtureInventory(t, inventoryStore, f)
	}
	submit := func(key, current, policy string) (operations.Operation, error) {
		return store.SubmitLoadBalancerTLSPolicy(ctx, lbConfigurationActor, scope, key, 1, operations.LoadBalancerTLSPolicyInput{
			Account: f.vendor, Region: f.region, AssetID: f.id, ListenerID: f.listener, CurrentPolicy: current, Policy: policy,
		})
	}
	f.shared.Store(true)
	if got := refresh(); got.Listeners[0].TLS.SecurityPolicyEditable {
		t.Fatal("shared ELB snapshot enabled TLS changes")
	}
	if _, err := submit("shared", huaweiTLSPreset, huaweiTLSStrict); !errors.Is(err, identity.ErrAccountStale) {
		t.Fatalf("shared ELB admission: %v", err)
	}
	f.shared.Store(false)
	if got := refresh(); !got.Listeners[0].TLS.SecurityPolicyEditable {
		t.Fatal("dedicated ELB snapshot omitted TLS write capability")
	}
	if _, err := submit("invalid-policy", huaweiTLSPreset, "unknown-preset"); !errors.Is(err, operations.ErrInvalid) {
		t.Fatalf("unknown policy admitted: %v", err)
	}

	var enabled atomic.Bool
	worker, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			cfg := profile
			cfg.AllowLoadBalancerTLSPolicy = enabled.Load()
			connected, err := publiccloud.Connect(ctx, binding.Provider, cfg, transport)
			if err != nil {
				return nil, err
			}
			if connected.Identity() != binding.RemoteIdentity {
				return nil, identity.ErrForbidden
			}
			return connected.InstanceOperator(), nil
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
			t.Error("Huawei TLS worker did not stop")
		}
	})
	approve := func(key, current, policy string) operations.Operation {
		t.Helper()
		op, err := submit(key, current, policy)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Approve(ctx, lbConfigurationReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
		var topic string
		if err := db.QueryRowContext(ctx, "SELECT topic FROM cmp_operation_tasks WHERE id=$1", op.ID).Scan(&topic); err != nil || topic != "cmp.load-balancer.huawei-tls-policy.v1" {
			t.Fatalf("Huawei TLS queue = %q, %v", topic, err)
		}
		return op
	}
	wait := func(op operations.Operation, status string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, lbConfigurationActor, op.ID, status, true)
	}
	enabled.Store(true)
	f.shared.Store(true)
	if got := wait(approve("parent-became-shared", huaweiTLSPreset, huaweiTLSStrict), "failed"); got.OutcomeReason != "load_balancer_tls_policy_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatalf("shared live ELB escaped preflight: %+v", got)
	}
	f.shared.Store(false)
	f.foreignPolicy.Store(true)
	if got := wait(approve("wrong-policy-project", huaweiTLSPreset, huaweiTLSCustom), "failed"); got.OutcomeReason != "load_balancer_tls_policy_preflight_unavailable" || f.writes.Load() != 0 {
		t.Fatalf("foreign custom policy escaped preflight: %+v", got)
	}
	f.foreignPolicy.Store(false)
	for _, change := range []struct{ key, current, next string }{
		{"preset-to-custom", huaweiTLSPreset, huaweiTLSCustom},
		{"custom-to-custom", huaweiTLSCustom, huaweiTLSSecond},
		{"custom-to-preset", huaweiTLSSecond, huaweiTLSStrict},
	} {
		if got := wait(approve(change.key, change.current, change.next), "succeeded"); got.OutcomeReason != "load_balancer_tls_policy_observed" || got.ProviderRequestID != fixtureLoadBalancerReceipt {
			t.Fatalf("Huawei TLS change lacks exact readback: %+v", got)
		}
		got := readHuaweiTLSFixtureInventory(t, inventoryStore, f).Listeners[0].TLS
		if got.SecurityPolicy != change.next || !got.SecurityPolicyEditable || got.ServerCertificateConfigured == nil || !*got.ServerCertificateConfigured {
			t.Fatalf("snapshot policy was not atomically updated for %s: %+v", change.key, got)
		}
	}
	f.dropReply.Store(true)
	last := approve("lost-reply", huaweiTLSStrict, huaweiTLSPreset)
	if got := wait(last, "observing"); got.ProviderRequestID != "" {
		t.Fatalf("lost Huawei reply retained a receipt: %+v", got)
	}
	waitPendingCloudObservation(t, db, last.ID)
	if got := readHuaweiTLSFixtureInventory(t, inventoryStore, f); got.Listeners[0].TLS.SecurityPolicy != huaweiTLSStrict {
		t.Fatal("Huawei pending parent caused premature confirmation")
	}
	var state string
	var leased bool
	err = db.QueryRowContext(ctx, `SELECT q.state,t.first_lease_at IS NOT NULL FROM cmp_operation_queue_snapshot AS q
      JOIN cmp_operation_tasks AS t ON (t.tenant_id,t.id)=(q.tenant_id,q.operation_id) WHERE q.operation_id=$1`, last.ID).Scan(&state, &leased)
	if err != nil || state == "anomaly" || !leased {
		t.Fatalf("failed to track Huawei TLS task: %s %t %v", state, leased, err)
	}
	var topicError interface{ SQLState() string }
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET topic='cmp.load-balancer.tls-policy.v1' WHERE id=$1`, last.ID); !errors.As(err, &topicError) || topicError.SQLState() != "23514" {
		t.Fatalf("Huawei TLS task could enter the Alibaba queue: %v", err)
	}
	enabled.Store(false)
	f.pending.Store(false)
	completed := wait(last, "succeeded")
	verifyFixtureLoadBalancerTLSEvidence(t, db, completed, profile, transport, false)
	if f.writes.Load() != 4 || f.customReads.Load() != 3 {
		t.Fatalf("unexpected Huawei requests: writes=%d, custom policy reads=%d", f.writes.Load(), f.customReads.Load())
	}
}

func readHuaweiTLSFixtureInventory(t *testing.T, store inventory.Store, f *huaweiListenerPolicyFixture) inventory.LoadBalancerConfiguration {
	t.Helper()
	got, err := store.ReadLoadBalancerConfiguration(t.Context(), lbConfigurationActor, inventory.LoadBalancerConfigurationQuery{
		Tenant: "tenant", Project: "project", Account: f.vendor, Region: f.region, ID: f.id,
	})
	if err != nil || len(got.Listeners) != 1 || got.Listeners[0].TLS == nil {
		t.Fatalf("Huawei TLS snapshot unavailable: %+v %v", got, err)
	}
	return got
}

func (f *huaweiListenerPolicyFixture) servePolicy(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	if r.Host == "iam.myhuaweicloud.com" {
		f.serve(t, w, r)
		return
	}
	prefix := "/v3/" + fixtureHuaweiProject + "/elb/"
	if r.Host != "elb."+f.region+".myhuaweicloud.com" || r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
		t.Error("Huawei TLS fixture received a foreign endpoint or credential")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	path := r.URL.Path
	parent := map[string]any{"id": f.id, "project_id": fixtureHuaweiProject, "name": "fixture", "guaranteed": !f.shared.Load(), "provisioning_status": "ACTIVE"}
	if f.pending.Load() {
		parent["provisioning_status"] = "PENDING_UPDATE"
	}
	policy := f.policy.Load().(string)
	listener := map[string]any{"id": f.listener, "project_id": fixtureHuaweiProject, "protocol": "HTTPS", "protocol_port": 443,
		"loadbalancers": []map[string]string{{"id": f.id}}, "tls_ciphers_policy": huaweiTLSPreset, "default_tls_container_ref": "fixture-certificate"}
	if policy == huaweiTLSCustom || policy == huaweiTLSSecond {
		listener["security_policy_id"] = policy
	} else {
		listener["tls_ciphers_policy"] = policy
	}
	page := func(key string, rows []map[string]any) {
		sendNetworkFixture(t, w, map[string]any{key: rows, "page_info": map[string]int{"current_count": len(rows)}})
	}
	if r.Method == http.MethodGet {
		switch path {
		case prefix + "loadbalancers":
			page("loadbalancers", []map[string]any{parent})
		case prefix + "loadbalancers/" + f.id:
			sendNetworkFixture(t, w, map[string]any{"loadbalancer": parent})
		case prefix + "listeners":
			page("listeners", []map[string]any{listener})
		case prefix + "pools":
			page("pools", []map[string]any{})
		case prefix + "listeners/" + f.listener:
			sendNetworkFixture(t, w, map[string]any{"listener": listener})
		case prefix + "security-policies/" + huaweiTLSCustom, prefix + "security-policies/" + huaweiTLSSecond:
			f.customReads.Add(1)
			project := fixtureHuaweiProject
			if f.foreignPolicy.Load() {
				project = "0123456789abcdef0123456789abcdef"
			}
			sendNetworkFixture(t, w, map[string]any{"security_policy": map[string]string{"id": path[len(prefix+"security-policies/"):], "project_id": project}})
		default:
			t.Errorf("unexpected Huawei TLS read %s", path)
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}
	var body map[string]map[string]json.RawMessage
	if r.Method != http.MethodPut || path != prefix+"listeners/"+f.listener || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 {
		t.Errorf("invalid Huawei TLS write path or body %s %s", r.Method, path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	update := body["listener"]
	custom := string(update["security_policy_id"])
	preset := string(update["tls_ciphers_policy"])
	switch {
	case len(update) == 1 && custom == `"`+huaweiTLSCustom+`"`:
		policy = huaweiTLSCustom
	case len(update) == 1 && custom == `"`+huaweiTLSSecond+`"`:
		policy = huaweiTLSSecond
	case len(update) == 2 && custom == "null" && preset == `"`+huaweiTLSStrict+`"`:
		policy = huaweiTLSStrict
	case len(update) == 2 && custom == "null" && preset == `"`+huaweiTLSPreset+`"`:
		policy = huaweiTLSPreset
	default:
		t.Error("Huawei TLS write changed unexpected fields or failed to clear the custom policy")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.writes.Add(1)
	f.policy.Store(policy)
	if f.dropReply.Load() {
		f.pending.Store(true)
		dropImageCreationReply(t, w)
		return
	}
	if policy == huaweiTLSCustom || policy == huaweiTLSSecond {
		listener["security_policy_id"] = policy
	} else {
		listener["tls_ciphers_policy"], listener["security_policy_id"] = policy, nil
	}
	sendNetworkFixture(t, w, map[string]any{"listener": listener, "request_id": fixtureLoadBalancerReceipt})
}
