package cloudtest

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestAcceptanceTencentCacheBackupCreation(t *testing.T) {
	testTencentCacheBackupCreation(t, false)
}

func testTencentCacheBackupCreation(t *testing.T, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	fixture := &tencentCacheBackupCreationFixture{cacheRenameFixture: &cacheRenameFixture{cacheFixture: cacheFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.TencentCVM, account: "100000012345", region: "ap-guangzhou"},
		id:                 "crs-fixture", product: provider.TencentRedis,
	}}}
	fixture.name.Store("original-name")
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
	submit := func(key string) operations.Operation {
		t.Helper()
		op, err := store.SubmitCacheBackup(ctx, cacheRenameActor, scope, key, 1, input)
		if err != nil {
			t.Fatal(err)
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
		return waitFixturePower(t, db, store, scope, cacheRenameActor, op.ID, state, true)
	}

	cancel := submit("cancel-before-lease")
	approve(cancel)
	checkTencentCacheBackupQueue(t, db, cancel.ID)
	canceled, err := store.CancelBeforeDispatch(ctx, cacheRenameActor, scope, cancel.ID)
	if err != nil || canceled.OutcomeReason != "canceled_before_dispatch" {
		t.Fatalf("queued backup could not be canceled: %+v %v", canceled, err)
	}
	var enabled atomic.Bool
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	startCacheBackupWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), fixture.cacheRenameFixture, transport, &enabled)
	disabled := submit("disabled")
	approve(disabled)
	if op := wait(disabled, "failed"); op.OutcomeReason != "cache_backup_disabled" || fixture.backupWrites.Load() != 0 {
		t.Fatalf("disabled request sent a native write: %+v", op)
	}
	enabled.Store(true)
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	first := submitCacheBackupCLI(t, local, body)
	if replay := submit("first"); replay.ID != first.ID {
		t.Fatalf("idempotent submission changed the receipt: %+v", replay)
	}
	if _, err := store.Approve(ctx, cacheRenameActor, scope, first.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved a backup: %v", err)
	}
	approve(first)
	first = wait(first, "succeeded")
	checkTencentCacheBackupResult(t, api, first, fixture, strconv.FormatInt(tencentFixtureBackupTask, 10))
	if fixture.backupWrites.Load() != 1 || fixture.secondPages.Load() != 1 || fixture.taskReads.Load() != 1 {
		t.Fatal("backup completed without exact task and full-page readback")
	}
	checkTencentCacheBackupSettlement(t, db, first.ID)
	checkCacheBackupReleaseEvidence(t, db, local, fixture.cacheRenameFixture, transport, first, fixture.backupWrites.Load)

	fixture.wrongTask.Store(true)
	wrong := submit("wrong-task-instance")
	approve(wrong)
	wrong = wait(wrong, "needs_review")
	if wrong.OutcomeReason != "cache_backup_requires_evidence" || fixture.backupWrites.Load() != 2 {
		t.Fatalf("a task for another instance allowed completion: %+v", wrong)
	}
	fixture.wrongTask.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, wrong.ID)
	wrong = wait(wrong, "succeeded")
	checkTencentCacheBackupResult(t, api, wrong, fixture, strconv.FormatInt(tencentFixtureBackupTask, 10))
	checkTencentCacheBackupSettlement(t, db, wrong.ID)
	if fixture.backupWrites.Load() != 2 {
		t.Fatal("read-only recovery made another write")
	}

	enabled.Store(true)
	fixture.loseReceipt.Store(true)
	fixture.duplicateMatch.Store(true)
	readsBeforeLoss := fixture.taskReads.Load()
	lost := submit("lost-receipt")
	approve(lost)
	lost = wait(lost, "needs_review")
	if lost.ProviderRequestID != "" || lost.OutcomeReason != "cache_backup_requires_evidence" || fixture.backupWrites.Load() != 3 {
		t.Fatalf("receipt loss and duplicate markers were not held for review: %+v", lost)
	}
	fixture.duplicateMatch.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, cacheRenameReviewer, lost.ID)
	lost = wait(lost, "succeeded")
	checkTencentCacheBackupResult(t, api, lost, fixture, "")
	checkTencentCacheBackupSettlement(t, db, lost.ID)
	if fixture.backupWrites.Load() != 3 || fixture.taskReads.Load() != readsBeforeLoss {
		t.Fatal("reconciliation replayed the write or queried a guessed task ID")
	}
	checkCacheBackupReleaseEvidence(t, db, local, fixture.cacheRenameFixture, transport, lost, fixture.backupWrites.Load)
}

func checkTencentCacheBackupQueue(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var topic, state string
	if err := db.QueryRowContext(t.Context(), `SELECT t.topic,q.state FROM cmp_operation_tasks AS t
		JOIN cmp_operation_queue_snapshot AS q ON (q.tenant_id,q.operation_id)=(t.tenant_id,t.id) WHERE t.id=$1`, id).Scan(&topic, &state); err != nil ||
		topic != "cmp.cache-backup.tencent.v1" || state != "ready" {
		t.Fatalf("invalid Tencent backup queue: topic=%s state=%s err=%v", topic, state, err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE cmp_operation_tasks SET topic='cmp.cache-backup.v1' WHERE id=$1`, id); err == nil {
		t.Fatal("the old Huawei queue accepted a Tencent backup intent")
	}
}

func checkTencentCacheBackupResult(t *testing.T, api http.Handler, op operations.Operation, f *tencentCacheBackupCreationFixture, taskID string) {
	t.Helper()
	last := f.last.Load()
	if op.ProviderRequestID != taskID || op.OutcomeReason != "cache_backup_observed" || op.CacheBackupIntent == nil ||
		op.CacheBackupIntent.BackupID != last.ID || op.CacheBackupIntent.OwnershipRevision != 1 {
		t.Fatalf("native task and backup file are not reported separately: %+v", op)
	}
	res := scheduleResponse(t, api, http.MethodGet, cacheRenameBase+"project/operations/"+op.ID, cacheRenameActor, "", "", http.StatusOK)
	if strings.Contains(res.Body.String(), last.Marker) {
		t.Fatal("operation details exposed the private backup marker")
	}
}

func checkTencentCacheBackupSettlement(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var firstLease bool
	var writes, successes int
	if err := db.QueryRowContext(t.Context(), `SELECT first_lease_at IS NOT NULL,
		(SELECT count(*) FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying'),
		(SELECT count(*) FROM cmp_operation_event_outbox JOIN cmp_instance_operation_events ON sequence=event_id
		 WHERE operation_id=$1 AND event_type='cache-instance.operation.succeeded')
		FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&firstLease, &writes, &successes); err != nil ||
		!firstLease || writes != 1 || successes != 1 {
		t.Fatalf("inconsistent task accounting: first lease=%v dispatch=%d success=%d err=%v", firstLease, writes, successes, err)
	}
}
