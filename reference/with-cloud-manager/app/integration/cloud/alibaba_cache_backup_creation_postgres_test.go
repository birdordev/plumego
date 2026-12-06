package cloudtest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaCacheBackupCreation(t *testing.T) {
	runAlibabaCacheBackupCreationCases(t, false)
}

func runAlibabaCacheBackupCreationCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	for _, name := range []string{"standard", "classic", "cloud-native"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testAlibabaCacheBackupCreation(t, name, checkSendGuard)
		})
	}
}

func testAlibabaCacheBackupCreation(t *testing.T, layout string, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	classic := layout == "classic"
	fixture := &alibabaCacheBackupCreationFixture{classic: classic, standard: layout == "standard", cacheRenameFixture: &cacheRenameFixture{cacheFixture: cacheFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1234567890123456", region: "cn-shanghai"},
		id:                 "r-fixture", product: provider.AlibabaTair,
	}}}
	seedCacheRename(t, db, fixture.cacheRenameFixture)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	if checkSendGuard {
		verifyCacheBackupWriteBlocked(t, db, fixture.cacheRenameFixture, cloudFixtureTransport{endpoint, remote.Client().Transport}, fixture.backupWrites.Load)
		return
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	local := managedBackupEvidenceAPI(t, api)
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	input := operations.CacheBackupInput{Account: fixture.vendor, Region: fixture.region, AssetID: fixture.id}
	var enabled atomic.Bool
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	startCacheBackupWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), fixture.cacheRenameFixture, transport, &enabled)
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, cacheRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	submit := func(key string) operations.Operation {
		t.Helper()
		op, err := store.SubmitCacheBackup(ctx, cacheRenameActor, scope, key, 1, input)
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, cacheRenameActor, op.ID, state, true)
	}

	disabled := submit("disabled")
	approve(disabled)
	if op := wait(disabled, "failed"); op.OutcomeReason != "cache_backup_disabled" || fixture.backupWrites.Load() != 0 {
		t.Fatalf("disabled backup called the vendor: %+v", op)
	}
	enabled.Store(true)
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	op := submitCacheBackupCLI(t, local, body)
	if replay := submit("first"); replay.ID != op.ID {
		t.Fatalf("idempotent replay created another operation: %+v", replay)
	}
	if _, err := store.Approve(ctx, cacheRenameActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved their own backup: %v", err)
	}
	fixture.badEvidence.Store(true)
	approve(op)
	op = wait(op, "needs_review")
	if op.OutcomeReason != "cache_backup_requires_evidence" || op.CacheBackupIntent == nil || len(op.CacheBackupIntent.BackupFileIDs) != 0 ||
		!slices.Equal(op.CacheBackupIntent.ProviderJobIDs, alibabaFixtureBackupJobs(classic)) {
		t.Fatalf("mismatched shard evidence did not stop publication: %+v", op)
	}
	fixture.badEvidence.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, op.ID)
	op = wait(op, "succeeded")
	checkAlibabaCacheBackupEvidence(t, api, op, fixture)
	checkAlibabaCacheBackupQueueAccounting(t, db, op.ID)
	if fixture.backupWrites.Load() != 1 || fixture.fileReads.Load() < 2 || (layout == "cloud-native" && fixture.clusterReads.Load() < 2) {
		t.Fatal("read-only repair repeated the mutation or skipped vendor evidence")
	}
	checkCacheBackupReleaseEvidence(t, db, local, fixture.cacheRenameFixture, transport, op, fixture.backupWrites.Load)
	if !classic {
		return
	}
	enabled.Store(true)
	fixture.loseReceipt.Store(true)
	reads := fixture.fileReads.Load()
	lost := submit("lost")
	approve(lost)
	lost = wait(lost, "needs_review")
	if lost.OutcomeReason != "cache_backup_receipt_missing" || lost.ProviderRequestID != "" || lost.CacheBackupIntent == nil ||
		len(lost.CacheBackupIntent.ProviderJobIDs) != 0 || fixture.backupWrites.Load() != 2 || fixture.fileReads.Load() != reads {
		t.Fatalf("lost receipt queried guessed jobs or retried creation: %+v", lost)
	}
	if _, err := store.RetryCreationObservation(ctx, cacheRenameReviewer, scope, lost.ID, operations.ObservationRetry{
		EvidenceRef: "fixture/review", ProviderResourceID: alibabaBackupJobA,
	}); !errors.Is(err, operations.ErrInvalid) {
		t.Fatalf("a supplied job ID bypassed the original receipt: %v", err)
	}
	if _, err := store.RetryCreationObservation(ctx, cacheRenameReviewer, scope, lost.ID, operations.ObservationRetry{
		EvidenceRef: "fixture/review",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("read-only retry bypassed the missing original receipt: %v", err)
	}
	if _, err := store.Resolve(ctx, cacheRenameReviewer, scope, lost.ID, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/unchecked-backup",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed the missing receipt: %v", err)
	}
}

func alibabaFixtureBackupJobs(classic bool) []string {
	jobs := []string{alibabaBackupJobA}
	if classic {
		jobs = append(jobs, alibabaBackupJobB)
	}
	return jobs
}

func checkAlibabaCacheBackupEvidence(t *testing.T, api http.Handler, op operations.Operation, f *alibabaCacheBackupCreationFixture) {
	t.Helper()
	backupID := "cb-fixture"
	if f.classic {
		backupID = ""
	}
	files := []string{strconv.FormatUint(alibabaBackupFileA, 10), strconv.FormatUint(alibabaBackupFileB, 10)}
	if f.standard {
		files = files[:1]
		backupID = files[0]
	}
	if op.OutcomeReason != "cache_backup_observed" || op.ProviderRequestID != alibabaBackupRequestID || op.CacheBackupIntent == nil ||
		op.CacheBackupIntent.BackupID != backupID || op.CacheBackupIntent.OwnershipRevision != 1 ||
		!slices.Equal(op.CacheBackupIntent.ProviderJobIDs, alibabaFixtureBackupJobs(f.classic)) ||
		!slices.Equal(op.CacheBackupIntent.BackupFileIDs, files) {
		t.Fatalf("incorrect Alibaba backup receipt or result: %+v", op)
	}
	res := scheduleResponse(t, api, http.MethodGet, cacheRenameBase+"project/operations/"+op.ID, cacheRenameActor, "", "", http.StatusOK)
	if strings.Contains(res.Body.String(), "fixture-private") || strings.Contains(res.Body.String(), "cmp-backup-") ||
		!strings.Contains(res.Body.String(), files[0]) {
		t.Fatal("operation details omitted verified evidence or exposed private fields")
	}
}

func checkAlibabaCacheBackupQueueAccounting(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var topic string
	var firstLease bool
	var applying, observing, succeeded int
	err := db.QueryRowContext(t.Context(), `SELECT topic,first_lease_at IS NOT NULL,
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying'),
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='observing'),
		(SELECT count(*) FROM cmp_operation_event_outbox JOIN cmp_instance_operation_events ON sequence=event_id
		 WHERE operation_id=$1 AND event_type='cache-instance.operation.succeeded')
		FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&topic, &firstLease, &applying, &observing, &succeeded)
	if err != nil || topic != "cmp.cache-backup.alibaba.v1" || !firstLease || applying != 1 || observing < 1 || succeeded != 1 {
		t.Fatalf("inconsistent Alibaba task accounting: topic=%s first=%t applying=%d observing=%d succeeded=%d err=%v",
			topic, firstLease, applying, observing, succeeded, err)
	}
}
