package cloudtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaClassicCacheRecovery(t *testing.T) {
	testAlibabaClassicCacheRecovery(t, false)
}

func testAlibabaClassicCacheRecovery(t *testing.T, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	f := &alibabaCacheCloneFixture{cacheFixture: cacheFixture{vpcCreationFixture: vpcCreationFixture{
		vendor: provider.AlibabaECS, account: "1234567890123456", region: "cn-shanghai"}, id: "r-fixture", product: provider.AlibabaTair},
		placement: provider.CacheRecoveryPlacement{VPC: "vpc-isolated", Subnet: "vsw-isolated", Zone: "cn-shanghai-b"}}
	f.classic = &alibabaClassicRestoreFixture{backup: &alibabaCacheBackupCreationFixture{
		cacheRenameFixture: &cacheRenameFixture{cacheFixture: cacheFixture{vpcCreationFixture: vpcCreationFixture{
			vendor: f.vendor, account: f.account, region: f.region}, id: f.id, product: f.product}}, classic: true,
	}}
	seedCacheRecovery(t, db, &f.cacheFixture, f.placement)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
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
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	stop := startAlibabaCacheRecoveryWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), f, transport, &enabled)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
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
	backup, err := store.SubmitCacheBackup(ctx, cacheRenameActor, scope, "classic-original-backup", 1,
		operations.CacheBackupInput{Account: f.vendor, Region: f.region, AssetID: f.id})
	if err != nil {
		t.Fatal(err)
	}

	input := operations.CacheRecoveryInput{Account: f.vendor, Region: f.region, CacheRecovery: provider.CacheRecovery{
		SourceID: f.id, BackupOperationID: backup.ID, Name: "classic-isolated", CacheRecoveryPlacement: f.placement}}
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "unfinished-backup", 1, input); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("recovery accepted an unfinished backup: %v", err)
	}
	approve(backup)
	backup = wait(backup, "succeeded")
	if backup.CacheBackupIntent == nil || len(backup.CacheBackupIntent.BackupFileIDs) != 2 || backup.CacheBackupIntent.BackupID != "" {
		t.Fatal("the classic backup did not leave shard evidence")
	}
	if checkSendGuard {
		stop()
		connector := cloudDispatchFixtureConnector(alibabaCacheRecoveryFixtureConfig(f, true), transport)
		verifyCacheRecoveryWriteBlocked(t, db, input, connector, f.writes.Load)
		return
	}
	alsoFile := input
	alsoFile.BackupID = "111"
	if _, err := store.SubmitCacheRecovery(ctx, cacheRenameActor, scope, "conflicting-inputs", 1, alsoFile); !errors.Is(err, operations.ErrInvalid) {
		t.Fatalf("recovery accepted simultaneous backup selectors: %v", err)
	}
	submit := func(key string) operations.Operation {
		t.Helper()
		payload, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		args := []string{"recover-cache-instance", "tenant", "project", "--idempotency-key", key, "--if-match", "1"}
		if err := commands.RunOperationsClient(ctx, args, local.URL, cacheRenameActor, bytes.NewReader(payload), &output, local.Client().Transport); err != nil {
			t.Fatal(err)
		}
		var op operations.Operation
		if err := json.Unmarshal(output.Bytes(), &op); err != nil || op.Status != "awaiting_approval" {
			t.Fatalf("invalid CLI recovery receipt %q: %v", op.Status, err)
		}
		return op
	}
	for _, scenario := range []struct {
		key  string
		mode int32
	}{{"missing-file", 1}, {"expired-file", 2}, {"duplicate-shard", 3}} {
		f.classic.badFile.Store(scenario.mode)
		op := submit(scenario.key)
		approve(op)
		if wait(op, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
			t.Fatalf("invalid backup evidence reached paid creation for %s", scenario.key)
		}
	}
	f.classic.badFile.Store(0)
	f.classic.extraSourceShard.Store(true)
	drift := submit("source-topology-drift")
	approve(drift)
	if wait(drift, "failed").OutcomeReason != "provider_creation_blocked" || f.writes.Load() != 0 {
		t.Fatal("an incomplete backup covered a changed source topology")
	}
	f.classic.extraSourceShard.Store(false)
	ok := submit("classic-recovery")
	if submit("classic-recovery").ID != ok.ID {
		t.Fatal("idempotency changed the recovery operation")
	}
	f.pending.Store(true)
	f.dropReply.Store(true)
	f.badTarget.Store(true)
	approve(ok)
	ok = wait(ok, "needs_review")
	if ok.ProviderRequestID != "" || ok.OutcomeReason != "cache_recovery_requires_evidence" || f.writes.Load() != 1 {
		t.Fatal("missing receipt or wrong target topology bypassed review")
	}
	f.badTarget.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, ok.ID)
	ok = wait(ok, "succeeded")
	if f.writes.Load() != 1 || f.classic.backup.backupWrites.Load() != 1 || ok.CacheRecoveryIntent == nil ||
		ok.CacheRecoveryIntent.BackupOperationID != backup.ID || ok.CacheRecoveryIntent.TargetID != f.last.Load().id {
		t.Fatal("the read-only review did not settle the original recovery")
	}
	checkCacheRecoveryEvidence(t, db, alibabaCacheRecoveryFixtureConfig(f, false), transport, ok, f.writes.Load, nil)
	var topic, reference string
	var leases bool
	var publication int
	err = db.QueryRowContext(ctx, `SELECT t.topic,i.classic_backup_operation_id,t.first_lease_at IS NOT NULL,
		(SELECT count(*) FROM cmp_operation_event_outbox box JOIN cmp_instance_operation_events e ON e.event_id=box.sequence
		 WHERE e.operation_id=i.operation_id AND box.event_type='cache-instance.operation.succeeded')
		FROM cmp_cache_recovery_intents i JOIN cmp_operation_tasks t ON t.id=i.operation_id
		WHERE i.operation_id=$1`, ok.ID).Scan(&topic, &reference, &leases, &publication)
	if err != nil || topic != "cmp.cache-recovery.alibaba-classic.v1" || reference != backup.ID || !leases || publication != 1 {
		t.Fatalf("invalid classic ledger evidence %q %t %d: %v", topic, leases, publication, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET topic='cmp.cache-recovery.alibaba.v1' WHERE id=$1`, ok.ID); err == nil {
		t.Fatal("previous Worker topic accepted a classic recovery")
	}
	res := scheduleResponse(t, api, http.MethodGet, cacheRenameBase+"project/operations/"+ok.ID, cacheRenameActor, "", "", http.StatusOK)
	for _, secret := range []string{f.last.Load().marker, fixtureAlibabaClonePassword, alibabaBackupDownloadURL, alibabaBackupJobA} {
		if strings.Contains(res.Body.String(), secret) {
			t.Fatal("recovery detail disclosed internal preflight evidence")
		}
	}
	enabled.Store(true)
	nextBackup, err := store.SubmitCacheBackup(ctx, cacheRenameActor, scope, "classic-next-backup", 1,
		operations.CacheBackupInput{Account: f.vendor, Region: f.region, AssetID: f.id})
	if err != nil {
		t.Fatal(err)
	}
	approve(nextBackup)
	nextBackup = wait(nextBackup, "succeeded")
	verifyClassicCacheRecoverySources(t, db, local, store, scope, input, backup, nextBackup)
}
