package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceTencentCacheRecovery(t *testing.T) {
	testTencentCacheRecovery(t, false)
}

func testTencentCacheRecovery(t *testing.T, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	f := &cacheCloneFixture{cacheFixture: cacheFixture{vpcCreationFixture: vpcCreationFixture{
		vendor: provider.TencentCVM, account: "100000012345", region: "ap-guangzhou"}, id: "crs-fixture", product: provider.TencentRedis},
		placement: provider.CacheRecoveryPlacement{VPC: "vpc-isolated", Subnet: "subnet-isolated", SecurityGroup: "sg-isolated", Zone: "ap-guangzhou-3"}}
	seedCacheRecovery(t, db, &f.cacheFixture, f.placement)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	input := operations.CacheRecoveryInput{Account: f.vendor, Region: f.region, CacheRecovery: provider.CacheRecovery{
		SourceID: f.id, BackupID: tencentFixtureBackupID, Name: "isolated-cache", CacheRecoveryPlacement: f.placement}}
	if checkSendGuard {
		connector := cloudDispatchFixtureConnector(tencentCacheRecoveryFixtureConfig(f, true), transport)
		verifyCacheRecoveryWriteBlocked(t, db, input, connector, f.writes.Load)
		return
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewTLSServer(api)
	t.Cleanup(local.Close)
	store := operations.NewStore(db)
	var enabled atomic.Bool
	startTencentCacheRecoveryWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), f, transport, &enabled)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	submit := func(key string) operations.Operation {
		t.Helper()
		op, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, key, 1, input)
		if err != nil || op.Status != "awaiting_approval" {
			t.Fatalf("unexpected recovery receipt: %+v %v", op, err)
		}
		return op
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, cacheRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitCacheRecoveryState(t, db, store, scope, op.ID, state)
	}
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "stale", 2, input); !errors.Is(err, identity.ErrAccountStale) {
		t.Fatalf("stale ownership was accepted: %v", err)
	}
	sameNetwork := input
	sameNetwork.VPC = f.network()
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "same-network", 1, sameNetwork); !errors.Is(err, identity.ErrAccountStale) {
		t.Fatalf("source network was accepted as a recovery destination: %v", err)
	}
	disabled := submit("disabled")
	approve(disabled)
	if wait(disabled, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
		t.Fatal("disabled recovery was dispatched")
	}
	enabled.Store(true)
	f.expired.Store(true)
	expired := submit("expired")
	approve(expired)
	if wait(expired, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
		t.Fatal("expired source backup was dispatched")
	}
	f.expired.Store(false)
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	args := []string{"recover-cache-instance", "tenant", "project", "--idempotency-key", "first", "--if-match", "1"}
	if err := commands.RunOperationsClient(ctx, args, local.URL, cacheRenameActor, bytes.NewReader(body), &output, local.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var first operations.Operation
	if err := json.Unmarshal(output.Bytes(), &first); err != nil || first.ID == "" || submit("first").ID != first.ID {
		t.Fatal("CLI recovery receipt did not replay idempotently")
	}
	if _, err := store.Approve(ctx, cacheRenameActor, scope, first.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("the requester approved their own recovery: %v", err)
	}
	f.pending.Store(true)
	approve(first)
	first = wait(first, "succeeded")
	checkTencentCacheRecoveryResult(t, db, api, f, first, fixtureCacheCloneReceipt)
	checkCacheRecoveryEvidence(t, db, tencentCacheRecoveryFixtureConfig(f, false), transport, first, f.writes.Load, nil)

	input.Name = "isolated-cache-lost"
	f.dropReply.Store(true)
	f.disableSSL.Store(true)
	lost := submit("lost-reply")
	approve(lost)
	lost = wait(lost, "needs_review")
	if lost.ProviderRequestID != "" || lost.OutcomeReason != "cache_recovery_requires_evidence" || f.writes.Load() != 2 {
		t.Fatalf("missing response or TLS drift was not fenced: %+v", lost)
	}
	if _, err := store.Resolve(ctx, cacheRenameReviewer, scope, lost.ID, operations.Resolution{Decision: "succeeded", EvidenceRef: "fixture/unverified"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed cache recovery evidence: %v", err)
	}
	enabled.Store(false)
	f.disableSSL.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, lost.ID)
	lost = wait(lost, "succeeded")
	checkTencentCacheRecoveryResult(t, db, api, f, lost, "")
	checkCacheRecoveryEvidence(t, db, tencentCacheRecoveryFixtureConfig(f, false), transport, lost, f.writes.Load, f.disableSSL.Store)
	if f.writes.Load() != 2 {
		t.Fatal("read-only reconciliation repeated a clone")
	}
}

func seedCacheRecovery(t *testing.T, db *sql.DB, f *cacheFixture, placement provider.CacheRecoveryPlacement) {
	t.Helper()
	seedCacheRename(t, db, &cacheRenameFixture{cacheFixture: cacheFixture{vpcCreationFixture: vpcCreationFixture{
		vendor: f.vendor, account: f.account, region: f.region,
	}, id: f.id, product: f.product}})
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `UPDATE cmp_inventory_objects AS o SET links=jsonb_build_array(jsonb_build_object('kind','network','relation','in_network','id',$1::text))
		FROM cmp_inventory_scopes AS s WHERE s.scope_id=o.scope_id AND s.kind='cache-instance' AND o.external_id=$2`, f.network(), f.id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT 'tenant',$1,$2,kind,1,now() FROM unnest(ARRAY['network','subnet','security-group']) kind`, f.vendor, f.region); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links)
		SELECT scope_id,source.id,source.id,'available',1,source.links FROM cmp_inventory_scopes JOIN (VALUES
			('network',$3::text,'[]'::jsonb),
			('subnet',$4::text,jsonb_build_array(jsonb_build_object('kind','network','relation','in_network','id',$3::text),
				jsonb_build_object('kind','zone','relation','in_zone','id',$5::text))),
			('security-group',$6::text,'[]'::jsonb)
		) AS source(kind,id,links) USING(kind) WHERE tenant_id='tenant' AND account_id=$1 AND region=$2 AND source.id<>''`,
		f.vendor, f.region, placement.VPC, placement.Subnet, placement.Zone, placement.SecurityGroup); err != nil {
		t.Fatal(err)
	}
}

func waitCacheRecoveryState(t *testing.T, db *sql.DB, store operations.Store, scope identity.Scope, id, state string) operations.Operation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		op, err := store.Get(ctx, cacheRenameActor, scope, id)
		if err != nil {
			t.Fatal(err)
		}
		if op.Status == state {
			return op
		}
		if op.Status == "succeeded" || op.Status == "failed" || op.Status == "needs_review" {
			t.Fatalf("recovery status %s, wanted %s, reason %s", op.Status, state, op.OutcomeReason)
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
			WHERE id=$1 AND status='queued' AND available_at>clock_timestamp()`, id); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s at %s (%s)", state, op.Status, op.OutcomeReason)
		case <-ticker.C:
		}
	}
}

func startTencentCacheRecoveryWorker(t *testing.T, store operations.Store, f *cacheCloneFixture, transport http.RoundTripper, enabled *atomic.Bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := publiccloud.Connect(ctx, binding.Provider, tencentCacheRecoveryFixtureConfig(f, enabled.Load()), transport)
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
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("cache recovery worker did not stop")
		}
	})
}

func tencentCacheRecoveryFixtureConfig(f *cacheCloneFixture, enabled bool) publiccloud.Config {
	cfg := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	if enabled {
		cfg.TencentCacheRecoveryTargets = map[string]publiccloud.TencentCacheRecoveryTarget{f.region: {
			CacheRecoveryPlacement: f.placement, Password: fixtureCacheClonePassword,
		}}
	}
	return cfg
}

func checkTencentCacheRecoveryResult(t *testing.T, db *sql.DB, api http.Handler, f *cacheCloneFixture, op operations.Operation, receipt string) {
	t.Helper()
	if op.OutcomeReason != "cache_recovery_observed" || op.ProviderRequestID != receipt || op.CacheRecoveryIntent == nil ||
		op.CacheRecoveryIntent.TargetID != f.last.Load().id || op.CacheRecoveryIntent.CacheRecoveryPlacement != f.placement {
		t.Fatalf("cache recovery result omitted bound evidence: %+v", op)
	}
	var kind, owner, sourceName string
	var dispatches, succeeds int
	err := db.QueryRowContext(t.Context(), `SELECT restored.cache_instance->>'product', own.project_id, source.name,
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying'),
		(SELECT count(*) FROM cmp_operation_event_outbox JOIN cmp_instance_operation_events ON sequence=event_id
		 WHERE operation_id=$1 AND event_type='cache-instance.operation.succeeded')
		FROM cmp_cache_recovery_intents AS i
		JOIN cmp_inventory_objects AS restored ON (restored.scope_id,restored.external_id)=(i.registered_scope_id,i.provider_resource_id)
		JOIN cmp_inventory_objects AS source ON (source.scope_id,source.external_id)=(restored.scope_id,$2)
		JOIN cmp_asset_ownership AS own ON (own.scope_id,own.external_id)=(restored.scope_id,restored.external_id)
		WHERE i.operation_id=$1`, op.ID, f.id).Scan(&kind, &owner, &sourceName, &dispatches, &succeeds)
	if err != nil || kind != provider.TencentRedis || owner != "project" || sourceName != "original-name" || dispatches != 1 || succeeds != 1 {
		t.Fatalf("cache clone settlement was inconsistent: %q %q %q %d %d %v", kind, owner, sourceName, dispatches, succeeds, err)
	}
	res := scheduleResponse(t, api, http.MethodGet, cacheRenameBase+"project/operations/"+op.ID, cacheRenameActor, "", "", http.StatusOK)
	if strings.Contains(res.Body.String(), fixtureCacheClonePassword) || strings.Contains(res.Body.String(), f.last.Load().marker) ||
		strings.Contains(res.Body.String(), "fixture-private-certificate") {
		t.Fatal("operation detail disclosed private recovery data")
	}
}
