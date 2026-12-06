package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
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

func TestAcceptanceAlibabaCacheRecovery(t *testing.T) {
	runAlibabaCacheRecoveryCases(t, false)
}

func runAlibabaCacheRecoveryCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	for _, mode := range []struct {
		name, backup string
		cluster      bool
	}{{"standard", strconv.FormatUint(alibabaBackupFileA, 10), false}, {"cloud-native-cluster", fixtureAlibabaCloneCluster, true}} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			testAlibabaCacheRecovery(t, mode.backup, mode.cluster, checkSendGuard)
		})
	}
}

func testAlibabaCacheRecovery(t *testing.T, backupID string, cluster, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	f := &alibabaCacheCloneFixture{cacheFixture: cacheFixture{vpcCreationFixture: vpcCreationFixture{
		vendor: provider.AlibabaECS, account: "1234567890123456", region: "cn-shanghai"}, id: "r-fixture", product: provider.AlibabaTair},
		placement: provider.CacheRecoveryPlacement{VPC: "vpc-isolated", Subnet: "vsw-isolated", Zone: "cn-shanghai-b"}, cluster: cluster}
	seedCacheRecovery(t, db, &f.cacheFixture, f.placement)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	input := operations.CacheRecoveryInput{Account: f.vendor, Region: f.region, CacheRecovery: provider.CacheRecovery{
		SourceID: f.id, BackupID: backupID, Name: "restored-cache", CacheRecoveryPlacement: f.placement}}
	if checkSendGuard {
		connector := cloudDispatchFixtureConnector(alibabaCacheRecoveryFixtureConfig(f, true), transport)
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
	startAlibabaCacheRecoveryWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), f, transport, &enabled)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	submit := func(key string) operations.Operation {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"recover-cache-instance", "tenant", "project", "--idempotency-key", key, "--if-match", "1"}
		var output bytes.Buffer
		if err := commands.RunOperationsClient(ctx, args, local.URL, cacheRenameActor, bytes.NewReader(body), &output, local.Client().Transport); err != nil {
			t.Fatal(err)
		}
		var receipt operations.Operation
		if err := json.Unmarshal(output.Bytes(), &receipt); err != nil || receipt.Status != "awaiting_approval" {
			t.Fatalf("invalid CLI recovery receipt: %v %s", err, receipt.Status)
		}
		return receipt
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, cacheRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, target string) operations.Operation {
		t.Helper()
		return waitCacheRecoveryState(t, db, store, scope, op.ID, target)
	}
	f.badBackup.Store(true)
	invalid := submit("bad-backup")
	approve(invalid)
	if wait(invalid, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
		t.Fatal("an unavailable or incomplete backup triggered a paid clone")
	}

	f.badBackup.Store(false)

	expectedWrites := int32(1)
	if !cluster {
		first := submit("first-restore")
		approve(first)
		first = wait(first, "succeeded")
		if first.ProviderRequestID != alibabaBackupRequestID || first.CacheRecoveryIntent == nil ||
			first.CacheRecoveryIntent.TargetID != f.last.Load().id {
			t.Fatal("the signed response was not recorded against its verified instance")
		}
		input.Name = "restored-cache-with-lost-response"
		expectedWrites++
	}
	recovery := submit("restore")
	if submit("restore").ID != recovery.ID {
		t.Fatal("the same application did not return the original receipt")
	}
	if _, err := store.Approve(ctx, cacheRenameActor, scope, recovery.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("the requester approved their own recovery: %v", err)
	}
	f.pending.Store(true)
	f.dropReply.Store(true)
	f.badTarget.Store(true)
	approve(recovery)
	recovery = wait(recovery, "needs_review")
	if recovery.ProviderRequestID != "" || recovery.OutcomeReason != "cache_recovery_requires_evidence" ||
		recovery.CacheRecoveryIntent == nil || recovery.CacheRecoveryIntent.TargetID != "" || f.writes.Load() != expectedWrites {
		t.Fatal("the lost response or unexpected access was treated as a completed restore")
	}

	enabled.Store(false)
	f.badTarget.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, recovery.ID)
	recovery = wait(recovery, "succeeded")
	last := f.last.Load()
	if recovery.ProviderRequestID != "" || recovery.CacheRecoveryIntent == nil || recovery.CacheRecoveryIntent.TargetID != last.id ||
		recovery.CacheRecoveryIntent.BackupID != backupID || f.writes.Load() != expectedWrites {
		t.Fatal("read-only reconciliation did not settle exactly one clone")
	}
	checkCacheRecoveryEvidence(t, db, alibabaCacheRecoveryFixtureConfig(f, false), transport, recovery, f.writes.Load, nil)
	var topic, product, project, original string
	var leased bool
	var succeeded int
	err = db.QueryRowContext(ctx, `SELECT t.topic,t.first_lease_at IS NOT NULL,asset.cache_instance->>'product',own.project_id,source.name,
		(SELECT count(*) FROM cmp_operation_event_outbox box JOIN cmp_instance_operation_events e ON box.sequence=e.event_id
		 WHERE e.operation_id=i.operation_id AND box.event_type='cache-instance.operation.succeeded')
		FROM cmp_cache_recovery_intents i JOIN cmp_operation_tasks t ON t.id=i.operation_id
		JOIN cmp_inventory_objects asset ON (asset.scope_id,asset.external_id)=(i.registered_scope_id,i.provider_resource_id)
		JOIN cmp_inventory_objects source ON (source.scope_id,source.external_id)=(asset.scope_id,$2)
		JOIN cmp_asset_ownership own ON (own.scope_id,own.external_id)=(asset.scope_id,asset.external_id)
		WHERE i.operation_id=$1`, recovery.ID, f.id).Scan(&topic, &leased, &product, &project, &original, &succeeded)
	if err != nil || topic != "cmp.cache-recovery.alibaba.v1" || !leased || product != provider.AlibabaTair ||
		project != "project" || original != "original-name" || succeeded != 1 {
		t.Fatalf("inconsistent inventory/queue settlement: %q %t %q %q %q %d %v", topic, leased, product, project, original, succeeded, err)
	}
	res := scheduleResponse(t, api, http.MethodGet, cacheRenameBase+"project/operations/"+recovery.ID, cacheRenameActor, "", "", http.StatusOK)
	for _, secret := range []string{last.marker, alibabaBackupDownloadURL, fixtureAlibabaClonePassword} {
		if strings.Contains(res.Body.String(), secret) {
			t.Fatal("operation details disclosed private recovery evidence")
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET topic='cmp.cache-recovery.tencent.v1' WHERE id=$1`, recovery.ID); err == nil {
		t.Fatal("the pre-upgrade team could claim the Alibaba clone")
	}
}

func startAlibabaCacheRecoveryWorker(t *testing.T, store operations.Store, f *alibabaCacheCloneFixture, transport http.RoundTripper, enabled *atomic.Bool) func() {
	t.Helper()
	worker, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := publiccloud.Connect(ctx, binding.Provider, alibabaCacheRecoveryFixtureConfig(f, enabled.Load()), transport)
			if err != nil {
				return nil, err
			}
			if client.Identity() != binding.RemoteIdentity {
				return nil, identity.ErrForbidden
			}
			return client.InstanceOperator(), nil
		})
	}()
	stop := sync.OnceFunc(func() {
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
	t.Cleanup(stop)
	return stop
}

func alibabaCacheRecoveryFixtureConfig(f *alibabaCacheCloneFixture, enabled bool) publiccloud.Config {
	cfg := publicCloudDispatchFixtureConfig(&f.vpcCreationFixture)
	cfg.AllowCacheBackup = f.classic != nil
	if enabled {
		cfg.AlibabaCacheRecoveryTargets = map[string]publiccloud.AlibabaCacheRecoveryTarget{f.region: {
			CacheRecoveryPlacement: f.placement, Password: fixtureAlibabaClonePassword,
		}}
	}
	return cfg
}
