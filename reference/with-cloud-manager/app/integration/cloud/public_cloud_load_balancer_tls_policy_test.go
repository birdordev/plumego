package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptancePublicCloudLoadBalancerTLSPolicy(t *testing.T) {
	for _, product := range []struct{ product, id, listener, protocol string }{
		{"alibaba-alb", "alb-fixture", "lsn-fixture", "HTTPS"},
		{"alibaba-nlb", "nlb-fixture", "lsn-fixture@443", "TCPSSL"},
	} {
		t.Run(product.product, func(t *testing.T) {
			t.Parallel()
			fixture := &loadBalancerRenameFixture{tlsPolicy: true, loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
				vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
				product:            product.product, id: product.id, listener: product.listener,
			}}
			testLoadBalancerTLSPolicy(t, fixture, product.protocol)
		})
	}
}

func TestLoadBalancerTLSPolicyWriteGuardAfterDispatch(t *testing.T) {
	db := dbtest.Open(t)
	f := &loadBalancerRenameFixture{tlsPolicy: true, loadBalancerConfigurationFixture: loadBalancerConfigurationFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
		product:            "alibaba-alb", id: "alb-fixture", listener: "lsn-fixture",
	}}
	seedLoadBalancerConfiguration(t, db, &f.loadBalancerConfigurationFixture)
	f.name.Store("old-policy")
	f.settled.Store(true)
	seedFixtureOperationRollout(t, db, f.vendor, f.region, "set-load-balancer-tls-policy")
	writeLoadBalancerGuardConfiguration(t, db, &f.loadBalancerConfigurationFixture, false, func(provider.LoadBalancerConfigurationRequest) provider.LoadBalancerConfiguration {
		return provider.LoadBalancerConfiguration{Listeners: []provider.LoadBalancerListener{{ID: f.listener, Port: 443, Protocol: "HTTPS",
			TLS: &provider.LoadBalancerListenerTLS{SecurityPolicy: "old-policy"}}}}
	})
	store := operations.NewStore(db)
	op, err := store.SubmitLoadBalancerTLSPolicy(t.Context(), lbConfigurationActor, identity.Scope{Tenant: "tenant", Project: "project"}, "tls-send-guard", 1,
		operations.LoadBalancerTLSPolicyInput{Account: f.vendor, Region: f.region, AssetID: f.id, ListenerID: f.listener, CurrentPolicy: "old-policy", Policy: "north-edge"})
	if err != nil {
		t.Fatal(err)
	}
	config := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	config.AllowLoadBalancerTLSPolicy = true
	transport := cloudDispatchFixtureTransport(t, func(w http.ResponseWriter, r *http.Request) { f.serveRename(t, w, r) })
	verifyLoadBalancerWriteBlockedAtSend(t, db, f.id, op, cloudDispatchFixtureConnector(config, transport), f.writes.Load)
}

func testLoadBalancerTLSPolicy(t *testing.T, f *loadBalancerRenameFixture, protocol string) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	seedLoadBalancerConfiguration(t, db, &f.loadBalancerConfigurationFixture)
	inventoryStore := inventory.NewStore(db)
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.LoadBalancer}
	reader := loadBalancerConfigurationReaderFunc(func(context.Context, provider.Scope, provider.LoadBalancerConfigurationRequest) (provider.LoadBalancerConfiguration, error) {
		return provider.LoadBalancerConfiguration{Listeners: []provider.LoadBalancerListener{{ID: f.listener, Protocol: protocol, Port: 443,
			TLS: &provider.LoadBalancerListenerTLS{SecurityPolicy: "old-policy", ServerCertificateConfigured: new(true)}}}}, nil
	})
	if err := inventoryStore.RefreshLoadBalancerConfiguration(ctx, key, provider.LoadBalancerConfigurationRequest{ID: f.id}, 1, reader); err != nil {
		t.Fatal(err)
	}
	f.name.Store("old-policy")
	f.settled.Store(true)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serveRename(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := operations.NewStore(db)
	worker, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	var enabled atomic.Bool
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AccessKeyID: fixtureLaunchKey,
				AccessKeySecret: fixtureLaunchSecret, SecurityToken: fixtureLaunchSession, AllowLoadBalancerTLSPolicy: enabled.Load()}
			client, err := publiccloud.Connect(ctx, binding.Provider, config, transport)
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
			t.Error("TLS policy worker did not stop")
		}
	})
	submit := func(project, key, current, desired string, want int) operations.Operation {
		t.Helper()
		data, err := json.Marshal(operations.LoadBalancerTLSPolicyInput{Account: f.vendor, Region: f.region, AssetID: f.id, ListenerID: f.listener, CurrentPolicy: current, Policy: desired})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/tenants/tenant/projects/"+project+"/load-balancers/tls-policy", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+lbConfigurationActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", `"1"`)
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("TLS policy request %q = %d, want %d: %s", key, res.Code, want, res.Body)
		}
		var op operations.Operation
		if want == http.StatusAccepted {
			testsupport.DecodeProjectData(t, res, &op)
		}
		return op
	}
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, lbConfigurationReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
		var topic string
		if err := db.QueryRowContext(ctx, "SELECT topic FROM cmp_operation_tasks WHERE id=$1", op.ID).Scan(&topic); err != nil || topic != "cmp.load-balancer.tls-policy.v1" {
			t.Fatalf("TLS policy topic = %q: %v", topic, err)
		}
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, lbConfigurationActor, op.ID, state, true)
	}
	submit("other", "wrong-project", "old-policy", "north-edge", http.StatusForbidden)
	submit("project", "wrong-policy", "different", "north-edge", http.StatusPreconditionFailed)
	disabled := submit("project", "disabled", "old-policy", "north-edge", http.StatusAccepted)
	if disabled.Status != "awaiting_approval" {
		t.Fatalf("TLS change bypassed independent approval: %+v", disabled)
	}
	if _, err := store.Approve(ctx, lbConfigurationActor, scope, disabled.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("self approval: %v", err)
	}
	approve(disabled)
	if got := wait(disabled, "failed"); got.OutcomeReason != "load_balancer_tls_policy_disabled" || f.writes.Load() != 0 {
		t.Fatalf("disabled TLS change: %+v", got)
	}
	enabled.Store(true)
	drift := submit("project", "remote-drift", "old-policy", "north-edge", http.StatusAccepted)
	f.name.Store("remote-drift")
	approve(drift)
	if got := wait(drift, "failed"); got.OutcomeReason != "load_balancer_tls_policy_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatalf("TLS drift escaped preflight: %+v", got)
	}
	f.name.Store("old-policy")
	change := submit("project", "normal", "old-policy", "north-edge", http.StatusAccepted)
	if replay := submit("project", "normal", "old-policy", "north-edge", http.StatusAccepted); replay.ID != change.ID {
		t.Fatal("idempotent submission created a second operation")
	}
	submit("project", "second-active", "old-policy", "south-edge", http.StatusConflict)
	f.dropReply.Store(f.product == "alibaba-nlb")
	approve(change)
	observing := wait(change, "observing")
	if (observing.ProviderRequestID == "") != f.dropReply.Load() {
		t.Fatalf("unexpected receipt after TLS update: %+v", observing)
	}
	var queuedState string
	var firstLeaseRecorded bool
	if err := db.QueryRowContext(ctx, `SELECT q.state,t.first_lease_at IS NOT NULL FROM cmp_operation_queue_snapshot AS q
        JOIN cmp_operation_tasks AS t ON (t.tenant_id,t.id)=(q.tenant_id,q.operation_id) WHERE q.operation_id=$1`, change.ID).
		Scan(&queuedState, &firstLeaseRecorded); err != nil || queuedState == "anomaly" || !firstLeaseRecorded {
		t.Fatalf("TLS queue monitoring lost the active task: state=%q first lease=%t, %v", queuedState, firstLeaseRecorded, err)
	}
	if f.dropReply.Load() {
		enabled.Store(false)
	}
	f.settled.Store(true)
	completed := wait(change, "succeeded")
	verifyFixtureLoadBalancerTLSEvidence(t, db, completed, publicCloudDispatchFixtureConfig(&f.vpcCreationFixture), transport, false)
	if completed.OutcomeReason != "load_balancer_tls_policy_observed" || completed.LoadBalancerTLSPolicyIntent == nil || f.writes.Load() != 1 || (!f.dropReply.Load() && f.jobReads.Load() == 0) {
		t.Fatalf("TLS change lacked exact evidence: %+v, writes %d, job reads %d", completed, f.writes.Load(), f.jobReads.Load())
	}
	config, err := inventoryStore.ReadLoadBalancerConfiguration(ctx, lbConfigurationActor, inventory.LoadBalancerConfigurationQuery{Tenant: "tenant", Project: "project", Account: f.vendor, Region: f.region, ID: f.id})
	if err != nil || len(config.Listeners) != 1 || config.Listeners[0].TLS == nil || config.Listeners[0].TLS.SecurityPolicy != "north-edge" ||
		config.Listeners[0].TLS.ServerCertificateConfigured == nil || !*config.Listeners[0].TLS.ServerCertificateConfigured {
		t.Fatalf("TLS confirmation did not preserve snapshot fields: %+v %v", config, err)
	}
	if !f.dropReply.Load() {
		return
	}

	enabled.Store(true)
	review := submit("project", "review-after-lost-reply", "north-edge", "south-edge", http.StatusAccepted)
	approve(review)
	wait(review, "observing")
	waitPendingCloudObservation(t, db, review.ID)
	f.wrongTarget.Store(true)
	wait(review, "needs_review")
	if _, err := store.Resolve(ctx, lbConfigurationReviewer, scope, review.ID, operations.Resolution{Decision: "succeeded", EvidenceRef: "tls-incident"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed TLS proof: %v", err)
	}
	f.wrongTarget.Store(false)
	f.settled.Store(true)
	enabled.Store(false)
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, err := store.RetryCreationObservation(deadline, lbConfigurationReviewer, scope, review.ID, operations.ObservationRetry{EvidenceRef: "tls-incident"})
		if err == nil {
			break
		}
		if !errors.Is(err, operations.ErrConflict) {
			t.Fatal(err)
		}
		select {
		case <-deadline.Done():
			t.Fatal("TLS review could not schedule a new read-only observation")
		case <-ticker.C:
		}
	}
	wait(review, "succeeded")
	if f.writes.Load() != 2 {
		t.Fatalf("reviewed TLS observation resent the cloud mutation: %d writes", f.writes.Load())
	}
}
