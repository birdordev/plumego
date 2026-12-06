package cloudtest

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceAlibabaCacheBackupCheckpointRecovery(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	const boundary = provider.MaxAlibabaCacheBackupJobs / 2
	fixture := &alibabaCacheBackupCreationFixture{classic: true, cacheRenameFixture: &cacheRenameFixture{cacheFixture: cacheFixture{
		vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1234567890123456", region: "cn-shanghai"},
		id:                 "r-fixture", product: provider.AlibabaTair,
	}}}
	fixture.jobs = make([]string, provider.MaxAlibabaCacheBackupJobs)
	for i := range fixture.jobs {
		fixture.jobs[i] = strconv.FormatUint(9007199254742000+uint64(i), 10)
	}
	counts := make([]atomic.Int32, len(fixture.jobs))
	var throttled atomic.Bool
	throttled.Store(true)
	fixture.serveFiles = func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		job := query.Get("BackupJobId")
		index := slices.Index(fixture.jobs, job)
		if index < 0 || !fixture.validObservationParams(query) {
			t.Error("unexpected checkpoint job or scope")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		counts[index].Add(1)
		if throttled.Load() && index >= boundary {
			w.Header().Set("Retry-After", "300")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		file := fixture.file(alibabaBackupFileA+uint64(index), job, "db-"+strconv.Itoa(index))
		writeCacheBackupFixtureJSON(t, w, map[string]any{"PageNumber": 1, "PageSize": 100, "TotalCount": 1,
			"Backups": map[string]any{"Backup": []map[string]any{file}}})
	}
	seedCacheRename(t, db, fixture.cacheRenameFixture)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	var enabled atomic.Bool
	enabled.Store(true)
	store := operations.NewStore(db).WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return connectCacheBackupFixture(ctx, binding, fixture.cacheRenameFixture, transport, enabled.Load(), beforeRead)
	})
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	op, err := store.SubmitCacheBackup(ctx, cacheRenameActor, scope, "large-backup", 1, operations.CacheBackupInput{
		Account: fixture.vendor, Region: fixture.region, AssetID: fixture.id,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Approve(ctx, cacheRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	stop := startCacheBackupWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), fixture.cacheRenameFixture, transport, &enabled)
	waitAlibabaCacheBackupCheckpoint(t, db, op.ID, boundary)
	stop()
	if counts[boundary].Load() != 1 || fixture.backupWrites.Load() != 1 {
		t.Fatal("unexpected number of native writes or throttle responses")
	}
	alterAlibabaCacheBackupCheckpoints(t, db, op.ID, fixture.jobs)
	throttled.Store(false)
	enabled.Store(false)
	stop = startCacheBackupWorker(t, store.WithDispatchRevision(managedBackupEvidenceRevision), fixture.cacheRenameFixture, transport, &enabled)
	op = waitAlibabaCacheBackupCheckpointSuccess(t, db, store, scope, op.ID)
	stop()
	if op.ProviderRequestID != alibabaBackupRequestID || op.OutcomeReason != "cache_backup_observed" || op.CacheBackupIntent == nil ||
		!slices.Equal(op.CacheBackupIntent.ProviderJobIDs, fixture.jobs) || len(op.CacheBackupIntent.BackupFileIDs) != len(fixture.jobs) {
		t.Fatalf("large backup lost receipt or file evidence: status=%s reason=%s", op.Status, op.OutcomeReason)
	}
	for i := range counts {
		want := int32(1)
		if i < 3 || i == boundary {
			want = 2
		}
		if counts[i].Load() != want || op.CacheBackupIntent.BackupFileIDs[i] != strconv.FormatUint(alibabaBackupFileA+uint64(i), 10) {
			t.Fatalf("job %d reads=%d want=%d or file evidence was changed", i, counts[i].Load(), want)
		}
	}
	if fixture.backupWrites.Load() != 1 {
		t.Fatal("recovery replayed the native backup submission")
	}
	checkAlibabaCacheBackupQueueAccounting(t, db, op.ID)
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_alibaba_cache_backup_checkpoints WHERE operation_id=$1`, op.ID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("terminal operation retained %d checkpoints: %v", remaining, err)
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	local := managedBackupEvidenceAPI(t, api)
	checkCacheBackupReleaseEvidence(t, db, local, fixture.cacheRenameFixture, transport, op, fixture.backupWrites.Load)
	for i := range counts {
		want := int32(2)
		if i < 3 || i == boundary {
			want++
		}
		if counts[i].Load() != want {
			t.Fatalf("采证未重新读取任务 %d，实际读取=%d，期望=%d", i, counts[i].Load(), want)
		}
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_alibaba_cache_backup_checkpoints WHERE operation_id=$1`, op.ID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("采证重新写入了检查点，数量=%d，错误=%v", remaining, err)
	}

}

func waitAlibabaCacheBackupCheckpoint(t *testing.T, db *sql.DB, id string, prefix int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		var operation, queue string
		var attempts, count int
		var cooldown bool
		err := db.QueryRowContext(ctx, `SELECT o.status,t.status,t.attempts,
			(SELECT count(*) FROM cmp_alibaba_cache_backup_checkpoints WHERE operation_id=o.operation_id),
			EXISTS(SELECT FROM cmp_operation_account_cooldowns WHERE (tenant_id,account_id)=(o.tenant_id,o.account_id) AND retry_at>clock_timestamp())
			FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON (t.tenant_id,t.id)=(o.tenant_id,o.operation_id)
			WHERE o.operation_id=$1`, id).Scan(&operation, &queue, &attempts, &count, &cooldown)
		if err != nil {
			t.Fatal(err)
		}
		if operation == "observing" && queue == "queued" && count == prefix && cooldown {
			if attempts != 1 {
				t.Fatalf("verified progress spent the retry budget: attempts=%d", attempts)
			}
			return
		}
		if operation == "observing" && queue == "queued" && count == 0 {
			if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
				WHERE id=$1 AND status='queued' AND NOT EXISTS
				(SELECT FROM cmp_operation_account_cooldowns WHERE (tenant_id,account_id)=('tenant',$2) AND retry_at>clock_timestamp())`, id, provider.AlibabaECS); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("checkpoint wait ended: operation=%s queue=%s jobs=%d cooldown=%t", operation, queue, count, cooldown)
		case <-tick.C:
		}
	}
}

func alterAlibabaCacheBackupCheckpoints(t *testing.T, db *sql.DB, id string, jobs []string) {
	t.Helper()
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, `UPDATE cmp_alibaba_cache_backup_checkpoints SET
		observed_at=CASE WHEN job_id=$2 THEN clock_timestamp()-interval '16 minutes' ELSE observed_at END,
		files=CASE WHEN job_id=$3 THEN jsonb_set(files,'{0,expires_at}',to_jsonb($5::text)) ELSE files END,
		request_id=CASE WHEN job_id=$4 THEN 'unrelated-receipt' ELSE request_id END,
		credential_revision=CASE WHEN job_id=$4 THEN credential_revision+1 ELSE credential_revision END
		WHERE operation_id=$1 AND job_id IN ($2,$3,$4)`, id, jobs[0], jobs[1], jobs[2], time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM cmp_operation_account_cooldowns WHERE (tenant_id,account_id)=('tenant',$1)`, provider.AlibabaECS); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1 AND status='queued'`, id); err != nil {
		t.Fatal(err)
	}
}

func waitAlibabaCacheBackupCheckpointSuccess(t *testing.T, db *sql.DB, store operations.Store, scope identity.Scope, id string) operations.Operation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		op, err := store.Get(ctx, cacheRenameActor, scope, id)
		if err != nil {
			t.Fatal(err)
		}
		if op.Status == "succeeded" {
			return op
		}
		if op.Status == "failed" || op.Status == "needs_review" {
			t.Fatalf("checkpoint recovery ended as %s: %s", op.Status, op.OutcomeReason)
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
			WHERE id=$1 AND status='queued' AND available_at>clock_timestamp()`, id); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("checkpoint recovery timed out in %s: %s", op.Status, op.OutcomeReason)
		case <-tick.C:
		}
	}
}
