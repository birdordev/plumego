package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

func TestAcceptanceHuaweiCacheRecovery(t *testing.T) {
	runHuaweiCacheRecoveryCases(t, false)
}

func runHuaweiCacheRecoveryCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	for _, mode := range []struct {
		name        string
		topology    string
		multiDB     bool
		loseReceipt bool
	}{
		{name: "known-receipt"}, {name: "lost-receipt", loseReceipt: true},
		{name: "redis-cluster", topology: provider.HuaweiCacheCluster, loseReceipt: true},
		{name: "proxy-single-db", topology: provider.HuaweiCacheProxy},
		{name: "proxy-multi-db", topology: provider.HuaweiCacheProxy, multiDB: true, loseReceipt: true},
	} {
		if checkSendGuard && mode.topology == "" && mode.loseReceipt {
			continue
		}
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			testHuaweiCacheRecovery(t, mode.topology, mode.multiDB, mode.loseReceipt, checkSendGuard)
		})
	}
}

func testHuaweiCacheRecovery(t *testing.T, topology string, multiDB, loseReceipt, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	f := &huaweiCacheRecoveryFixture{cacheFixture: cacheFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
		id:                 "70000000-0000-4000-8000-000000000019", product: provider.HuaweiDCS},
		placement: provider.CacheRecoveryPlacement{
			VPC: "70000000-0000-4000-8000-000000000012", Subnet: "70000000-0000-4000-8000-000000000013", Zone: "cn-north-4a"}}
	if topology != "" {
		f.cluster = &huaweiCacheClusterFixture{mode: topology, multiDB: multiDB}
	}
	seedCacheRecovery(t, db, &f.cacheFixture, f.placement)
	seedHuaweiCacheRecoveryDestination(t, db, f)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	input := operations.CacheRecoveryInput{Account: f.vendor, Region: f.region, CacheRecovery: provider.CacheRecovery{
		SourceID: f.id, BackupID: huaweiRestoreBackupID, Name: huaweiRestoreTargetName, DestinationID: huaweiRestoreTargetID,
		DestinationRevision: 1, DestinationMode: topology, ProxyMultiDB: multiDB, CacheRecoveryPlacement: f.placement}}
	if checkSendGuard {
		connector := cloudDispatchFixtureConnector(huaweiCacheRecoveryFixtureConfig(f, true), transport)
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
	enabled.Store(true)
	startHuaweiCacheRecoveryWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), f, transport, &enabled)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	submit := func(key string) operations.Operation {
		t.Helper()
		payload, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"recover-cache-instance", "tenant", "project", "--idempotency-key", key, "--if-match", "1"}
		var output bytes.Buffer
		if err := commands.RunOperationsClient(ctx, args, local.URL, cacheRenameActor, bytes.NewReader(payload), &output, local.Client().Transport); err != nil {
			t.Fatal(err)
		}
		var receipt operations.Operation
		if err := json.Unmarshal(output.Bytes(), &receipt); err != nil || receipt.Status != "awaiting_approval" {
			t.Fatalf("unexpected recovery receipt %q: %v", receipt.Status, err)
		}
		return receipt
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

	bad := input
	bad.DestinationID = input.SourceID
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "source-as-target", 1, bad); !errors.Is(err, operations.ErrInvalid) {
		t.Fatalf("source accepted as recovery target: %v", err)
	}
	bad = input
	bad.DestinationRevision++
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "stale-target", 1, bad); !errors.Is(err, identity.ErrAccountStale) {
		t.Fatalf("stale target revision accepted: %v", err)
	}

	pending := submit("canceled")
	checkCacheRecoveryReservations(t, db, pending.ID, 2)
	for index, asset := range []string{f.id, huaweiRestoreTargetID} {
		if _, err := store.SubmitCacheBackup(ctx, cacheRenameActor, scope, fmt.Sprintf("reserved-%d", index), 1, operations.CacheBackupInput{
			Account: f.vendor, Region: f.region, AssetID: asset,
		}); !errors.Is(err, operations.ErrConflict) {
			t.Fatalf("cache backup could bypass a recovery reservation: %v", err)
		}
	}
	if _, err := store.CancelBeforeDispatch(ctx, cacheRenameActor, scope, pending.ID); err != nil {
		t.Fatal(err)
	}
	checkCacheRecoveryReservations(t, db, pending.ID, 0)

	if !loseReceipt {
		f.hasData.Store(true)
		nonempty := submit("nonempty")
		approve(nonempty)
		if wait(nonempty, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
			t.Fatal("nonempty target reached the migration API")
		}
		f.hasData.Store(false)
		f.sslEnabled.Store(true)
		ssl := submit("ssl-enabled")
		approve(ssl)
		if wait(ssl, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
			t.Fatal("target requiring SSL reached the migration API")
		}
		f.sslEnabled.Store(false)
	}
	if f.cluster != nil {
		checkHuaweiCacheClusterPreflight(t, f, submit, approve, wait)
	}
	op := submit("restore")
	if submit("restore").ID != op.ID {
		t.Fatal("idempotent replay returned a new operation")
	}
	checkCacheRecoveryReservations(t, db, op.ID, 2)
	if _, err := store.Approve(ctx, cacheRenameActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester could approve their operation: %v", err)
	}
	f.dropReply.Store(loseReceipt)
	f.badReadback.Store(loseReceipt)
	f.pending.Store(true)
	approve(op)
	if loseReceipt {
		op = wait(op, "needs_review")
		if op.ProviderRequestID != "" || op.OutcomeReason != "cache_recovery_requires_evidence" || f.writes.Load() != 1 {
			t.Fatal("mismatched read-back was accepted after the receipt was lost")
		}
		checkCacheRecoveryReservations(t, db, op.ID, 2)
		enabled.Store(false)
		f.badReadback.Store(false)
		retryNameChangeObservation(t, store, scope, cacheRenameReviewer, op.ID)
	}
	op = wait(op, "succeeded")
	checkCacheRecoveryReservations(t, db, op.ID, 0)
	expectedReceipt := huaweiRestoreTaskID
	if loseReceipt {
		expectedReceipt = ""
	}
	if op.ProviderRequestID != expectedReceipt || f.writes.Load() != 1 || op.CacheRecoveryIntent == nil ||
		op.CacheRecoveryIntent.TargetID != huaweiRestoreTargetID || op.CacheRecoveryIntent.DestinationID != huaweiRestoreTargetID ||
		op.CacheRecoveryIntent.DestinationRevision != 1 || op.CacheRecoveryIntent.DestinationMode != topology || op.CacheRecoveryIntent.ProxyMultiDB != multiDB {
		t.Fatalf("unexpected recovery evidence %s %q", op.Status, op.ProviderRequestID)
	}
	assertHuaweiCacheRecoveryPublication(t, db, op.ID, topology)
	checkCacheRecoveryEvidence(t, db, huaweiCacheRecoveryFixtureConfig(f, false), transport, op, f.writes.Load, nil)
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "reuse-target", 1, input); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("previously used target was available for another import: %v", err)
	}
	res := scheduleResponse(t, api, http.MethodGet, cacheRenameBase+"project/operations/"+op.ID, cacheRenameActor, "", "", http.StatusOK)
	for _, secret := range []string{huaweiRestorePassword, *f.marker.Load(), huaweiRestoreAccessIP} {
		if strings.Contains(res.Body.String(), secret) {
			t.Fatal("operation detail disclosed private migration data")
		}
	}
}

func seedHuaweiCacheRecoveryDestination(t *testing.T, db *sql.DB, f *huaweiCacheRecoveryFixture) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,cache_instance,links)
		SELECT scope_id,$3,$4,'available',1,jsonb_build_object('product','huawei-dcs','engine','redis'),
			jsonb_build_array(jsonb_build_object('kind','network','relation','in_network','id',$5::text))
		FROM cmp_inventory_scopes WHERE (tenant_id,account_id,region,kind)=('tenant',$1,$2,'cache-instance')`, f.vendor, f.region,
		huaweiRestoreTargetID, huaweiRestoreTargetName, f.placement.VPC)
	if err != nil {
		t.Fatal(err)
	}
}

func checkCacheRecoveryReservations(t *testing.T, db *sql.DB, id string, want int) {
	t.Helper()
	var count int
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_cache_rename_reservations WHERE operation_id=$1`, id).Scan(&count)
	if err != nil || count != want {
		t.Fatalf("expected %d reservations, saw %d: %v", want, count, err)
	}
}

func assertHuaweiCacheRecoveryPublication(t *testing.T, db *sql.DB, id, topology string) {
	t.Helper()
	var consumed, leased bool
	var target, topic string
	var events, dispatches int
	err := db.QueryRowContext(t.Context(), `SELECT i.destination_consumed,i.provider_resource_id,task.topic,task.first_lease_at IS NOT NULL,
		(SELECT count(*) FROM cmp_operation_event_outbox box JOIN cmp_instance_operation_events ev ON box.sequence=ev.event_id
		 WHERE ev.operation_id=i.operation_id AND box.event_type='cache-instance.operation.succeeded'),
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=i.operation_id AND status='applying')
		FROM cmp_cache_recovery_intents i JOIN cmp_operation_tasks task ON task.id=i.operation_id WHERE i.operation_id=$1`, id).
		Scan(&consumed, &target, &topic, &leased, &events, &dispatches)
	expected, incompatible := "cmp.cache-recovery.huawei.v1", "cmp.cache-recovery.tencent.v1"
	if topology != "" {
		expected, incompatible = "cmp.cache-recovery.huawei-cluster.v1", "cmp.cache-recovery.huawei.v1"
	}
	if err != nil || !consumed || !leased || topic != expected || target != huaweiRestoreTargetID || events != 1 || dispatches != 1 {
		t.Fatalf("invalid durable publication %t %q %t %d %d: %v", consumed, topic, leased, events, dispatches, err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_operation_tasks SET topic=$2 WHERE id=$1`, id, incompatible); err == nil {
		t.Fatal("pre-upgrade worker topic accepted a Huawei import")
	}
}

func startHuaweiCacheRecoveryWorker(t *testing.T, store operations.Store, f *huaweiCacheRecoveryFixture, transport http.RoundTripper, enabled *atomic.Bool) {
	t.Helper()
	worker, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := publiccloud.Connect(ctx, binding.Provider, huaweiCacheRecoveryFixtureConfig(f, enabled.Load()), transport)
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

func huaweiCacheRecoveryFixtureConfig(f *huaweiCacheRecoveryFixture, enabled bool) publiccloud.Config {
	opts := publiccloud.HuaweiCacheRecoveryTarget{CacheRecoveryPlacement: f.placement, AllowedIP: huaweiRestoreAccessIP}
	if f.cluster != nil {
		opts.Mode = f.cluster.mode
	}
	if enabled {
		opts.Password = huaweiRestorePassword
	}
	cfg := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	cfg.AllowHuaweiCacheRecovery = enabled
	cfg.HuaweiCacheRecoveryTargets = map[string]publiccloud.HuaweiCacheRecoveryTarget{huaweiRestoreTargetID: opts}
	return cfg
}
