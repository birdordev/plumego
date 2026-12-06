package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const bucketVersionActor = "fixture-bucket-versioning-operator"
const bucketVersionApprover = "fixture-bucket-versioning-approver"
const bucketMutationFixtureRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestAcceptancePublicCloudBucketVersioningChange(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			testBucketVersioningChange(t, f)
		})
	}
}

func bucketMutationFixtures() []*bucketFixture {
	return []*bucketFixture{
		{vpcCreationFixture: vpcCreationFixture{vendor: provider.TencentCVM, account: "100000000001", region: "ap-guangzhou"},
			command: "tencent", product: provider.TencentCOS, name: "fixture-first-1250000000", location: "ap-beijing"},
		{vpcCreationFixture: vpcCreationFixture{vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou"},
			command: "alibaba", product: provider.AlibabaOSS, name: "fixture-first-oss", location: "cn-shanghai"},
		{vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
			command: "huawei", product: provider.HuaweiOBS, name: "fixture-first-obs", location: "cn-north-4"},
	}
}

func testBucketVersioningChange(t *testing.T, f *bucketFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), bucketVersionActor, bucketVersionApprover)
	var writes atomic.Int32
	var loseReceipt atomic.Bool
	f.versionMode.Store(2)
	f.putVersioning = func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			XMLName xml.Name `xml:"VersioningConfiguration"`
			Status  string   `xml:"Status"`
		}
		if err := xml.NewDecoder(r.Body).Decode(&input); err != nil || r.Header.Get("Content-Type") != "application/xml" {
			t.Errorf("invalid bucket versioning document: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch input.Status {
		case "Enabled":
			f.versionMode.Store(0)
		case "Suspended":
			f.versionMode.Store(3)
		default:
			t.Errorf("unsupported native versioning state %q", input.Status)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writes.Add(1)
		if loseReceipt.Load() {
			f.versionMode.Store(4)
			panic(http.ErrAbortHandler)
		}
		switch f.vendor {
		case provider.TencentCVM:
			w.Header().Set("X-Cos-Request-Id", "bucket-fixture-cos")
		case provider.AlibabaECS:
			w.Header().Set("X-Oss-Request-Id", "bucket-fixture-oss")
		case provider.HuaweiECS:
			w.Header().Set("X-Obs-Request-Id", "bucket-fixture-obs")
		}
		w.WriteHeader(http.StatusOK)
	}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serveBuckets(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	const ref = "fixture/snapshot-delete"
	profile := writeBucketMutationFixtureProfile(t, f, ref, true, false)
	id := f.name + "@" + fixtureBucketOld
	for _, args := range [][]string{
		{"scan-" + f.command, "tenant", f.vendor, "global", "object-bucket"},
		{"refresh-" + f.command + "-bucket-versioning", "tenant", f.vendor, id},
		{"refresh-" + f.command + "-bucket-replication", "tenant", f.vendor, id},
		{"refresh-" + f.command + "-bucket-retention", "tenant", f.vendor, id},
	} {
		if err := cloud.RunPublicCloud(ctx, db, args, f.vendor, profile, transport); err != nil {
			t.Fatal(err)
		}
	}
	f.retentionMode.Store(fixtureRetentionDenied)

	ops := operations.NewStore(db)
	assertRecovered := startBucketMutationFixtureWorker(t, db, profile, "versioning", transport, &writes)
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, bucketMutationFixtureRevision)
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := ops.Approve(ctx, bucketVersionApprover, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, status string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, ops, scope, bucketVersionActor, op.ID, status, true)
	}
	enable := operations.BucketVersioningInput{Account: f.vendor, AssetID: id, Current: provider.BucketVersioningDisabled, Target: provider.BucketVersioningEnabled}
	submit := func(project, key, revision string, input operations.BucketVersioningInput, expected int) operations.Operation {
		t.Helper()
		return submitFixtureBucketVersioning(t, app, project, key, revision, input, expected)
	}
	submit("other", "wrong-project", "1", enable, http.StatusForbidden)
	submit("project", "stale-revision", "2", enable, http.StatusPreconditionFailed)
	alternate := enable
	alternate.Current = provider.BucketVersioningSuspended
	submit("project", "stale-state", "1", alternate, http.StatusPreconditionFailed)
	alternate.Target = provider.BucketVersioningDisabled
	submit("project", "invalid-target", "1", alternate, http.StatusBadRequest)
	op := submitBucketVersioningCLI(t, server, enable)
	replay := submit("project", "enable", "1", enable, http.StatusAccepted)
	if replay.ID != op.ID || op.Status != "awaiting_approval" || writes.Load() != 0 {
		t.Fatalf("invalid idempotent submission: first=%+v replay=%+v", op, replay)
	}
	if _, err := ops.Approve(ctx, bucketVersionActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("self-approval was accepted: %v", err)
	}
	submit("project", "competing", "1", enable, http.StatusConflict)
	verifyBucketWriteReadBudget(t, db, f, op.ID, &writes, func() { approve(op) })
	done := wait(op, "succeeded")
	assertRecovered(op.ID)
	if writes.Load() != 1 || done.BucketVersioningIntent == nil || done.BucketVersioningIntent.Location != f.location ||
		done.BucketVersioningIntent.Target != provider.BucketVersioningEnabled || done.ProviderRequestID == "" {
		t.Fatalf("incomplete enable: %+v writes=%d", done, writes.Load())
	}
	successEvidence := checkBucketSettingEvidence(t, db, f, done, profile, transport, "")
	f.retentionMode.Store(fixtureRetentionAbsent)

	suspend := enable
	suspend.Current, suspend.Target = provider.BucketVersioningEnabled, provider.BucketVersioningSuspended
	applyRejectedSuspension := func(key string) operations.Operation {
		op := submit("project", key, "1", suspend, http.StatusAccepted)
		approve(op)
		return wait(op, "failed")
	}
	checkBucketReplicationGuard(t, db, server, f, &writes, done, successEvidence, applyRejectedSuspension)
	checkBucketRetentionVersioningGuard(t, db, server, f, &writes, done, successEvidence, applyRejectedSuspension)
	if f.vendor == provider.TencentCVM {
		f.replicationMode.Store(fixtureReplicationInactive)
	}
	loseReceipt.Store(true)
	paused := submit("project", "suspend", "1", suspend, http.StatusAccepted)
	approve(paused)
	pending := wait(paused, "needs_review")
	if writes.Load() != 2 || pending.ProviderRequestID != "" {
		t.Fatalf("unknown write did not enter review: %+v writes=%d", pending, writes.Load())
	}
	if _, err := ops.Resolve(ctx, bucketVersionApprover, scope, paused.ID, operations.Resolution{Decision: "succeeded", EvidenceRef: "fixture/manual"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed remote evidence: %v", err)
	}
	f.versionMode.Store(3)
	f.replicationMode.Store(fixtureReplicationDenied)
	f.retentionMode.Store(fixtureRetentionDenied)
	retryNameChangeObservation(t, ops, scope, bucketVersionApprover, paused.ID)
	pausedDone := wait(paused, "succeeded")
	checkBucketSettingEvidence(t, db, f, pausedDone, profile, transport, done.ID)
	f.replicationMode.Store(fixtureReplicationAbsent)
	f.retentionMode.Store(fixtureRetentionAbsent)
	if writes.Load() != 2 {
		t.Fatalf("observation retried the provider write: %d", writes.Load())
	}
	if f.vendor == provider.HuaweiECS {
		f.replicationMode.Store(fixtureReplicationInactive)
		resume := enable
		resume.Current = provider.BucketVersioningSuspended
		op := submit("project", "obs-inactive-replication-resume", "1", resume, http.StatusAccepted)
		approve(op)
		checkBucketVersioningGuardEvent(t, db, wait(op, "failed"), operations.BucketVersioningReplicationProtected)
		f.replicationMode.Store(fixtureReplicationAbsent)
		if writes.Load() != 2 {
			t.Fatalf("保留停用复制规则的 OBS 桶收到恢复版本控制的写入：%d", writes.Load())
		}
	}
	var snapshot inventory.BucketVersioningSnapshot
	path := "/v1/tenants/tenant/projects/project/assets/object-buckets/" + url.PathEscape(id) + "/versioning?account=" + url.QueryEscape(f.vendor)
	testsupport.DecodeProjectData(t, scheduleResponse(t, app, http.MethodGet, path, bucketVersionActor, "", "", http.StatusOK), &snapshot)
	if snapshot.State != provider.BucketVersioningSuspended {
		t.Fatalf("observation was not published: %+v", snapshot)
	}
	var outbox int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox
		WHERE event_type='object-bucket.operation.succeeded'`).Scan(&outbox); err != nil || outbox != 2 {
		t.Fatalf("unexpected terminal events: count=%d error=%v", outbox, err)
	}

	f.recreated.Store(true)
	enable.Current = provider.BucketVersioningSuspended
	stale := submit("project", "old-bucket-incarnation", "1", enable, http.StatusAccepted)
	approve(stale)
	wait(stale, "failed")
	if writes.Load() != 2 {
		t.Fatal("same-name replacement received a write")
	}
	f.recreated.Store(false)
	loseReceipt.Store(false)
	pitrExec(t, db, `CREATE SEQUENCE fixture_bucket_arm_attempt;
		CREATE FUNCTION fixture_record_bucket_arm() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			PERFORM nextval('fixture_bucket_arm_attempt');
			RETURN NEW;
		END $$;
		CREATE TRIGGER a_fixture_record_bucket_arm BEFORE UPDATE OF status ON cmp_instance_operations
		FOR EACH ROW WHEN (OLD.status='queued' AND NEW.status='applying') EXECUTE FUNCTION fixture_record_bucket_arm()`)
	frozen := submit("project", "frozen-during-dispatch", "1", enable, http.StatusAccepted)
	f.changeDuringBucketRead(2, func(ctx context.Context) error {
		_, err := ops.FreezeRecoveryDispatch(ctx, "fixture/bucket-final-list")
		return err
	})
	approve(frozen)
	pitrWait(t, "worker to attempt dispatch with recovery frozen", func(ctx context.Context) (bool, error) {
		var attempted bool
		err := db.QueryRowContext(ctx, "SELECT is_called FROM fixture_bucket_arm_attempt").Scan(&attempted)
		return attempted, err
	})
	canceled, err := ops.CancelBeforeDispatch(ctx, bucketVersionActor, scope, frozen.ID)
	if err != nil || canceled.OutcomeReason != "canceled_before_dispatch" ||
		f.beforeList.Load() != nil || writes.Load() != 2 || f.versionMode.Load() != 3 {
		t.Fatalf("recovery freeze did not prevent dispatch: %+v, writes=%d, err=%v", canceled, writes.Load(), err)
	}
}

func writeBucketMutationFixtureProfile(t *testing.T, f *bucketFixture, ref string, allowVersioning, allowEncryption bool) string {
	t.Helper()
	return writeFixtureBucketProfile(t, f, ref, publiccloud.Config{AllowBucketVersioningChanges: allowVersioning, AllowBucketEncryptionEnable: allowEncryption})
}

func writeFixtureBucketProfile(t *testing.T, f *bucketFixture, ref string, config publiccloud.Config) string {
	t.Helper()
	config.AccountID, config.Regions, config.BucketListAccountWide = f.account, []string{f.region}, true
	if f.vendor == provider.HuaweiECS {
		config.ProjectID, config.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		config.Regions = append(config.Regions, f.location)
		config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	data, err := json.Marshal(cloud.PublicCloudProfile{Ref: ref, Config: config})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func startBucketMutationFixtureWorker(t *testing.T, db *sql.DB, profile, setting string, transport http.RoundTripper, writes *atomic.Int32) func(string) {
	t.Helper()
	pitrExec(t, db, `CREATE SEQUENCE fixture_bucket_confirmation_conflict;
		CREATE FUNCTION fixture_bucket_confirmation_retry() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.outcome_reason IN ('bucket_versioning_observed','bucket_encryption_observed','bucket_public_access_block_observed')
				AND NOT (SELECT is_called FROM fixture_bucket_confirmation_conflict) THEN
				PERFORM nextval('fixture_bucket_confirmation_conflict');
				RAISE EXCEPTION 'fixture bucket confirmation serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_bucket_confirmation_retry BEFORE UPDATE OF outcome_reason ON cmp_instance_operations
			FOR EACH ROW EXECUTE FUNCTION fixture_bucket_confirmation_retry();`)
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	arm := sync.OnceFunc(func() { fault.armed.Store(true) })
	var settingReads atomic.Int32
	var checkingIncarnation atomic.Bool
	workerTransport := pitrPowerTransport(func(r *http.Request) (*http.Response, error) {
		res, err := transport.RoundTrip(r)
		if err == nil && writes.Load() == 1 && r.Method == http.MethodGet && r.URL.Path == "/" {
			if r.URL.RawQuery == setting {
				settingReads.Add(1)
				checkingIncarnation.Store(true)
			} else if checkingIncarnation.Swap(false) {
				// 配置点查之后还要列桶复核归属，读取预算在发出该请求前已提交。
				arm()
			}
		}
		return res, err
	})
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	store := operations.NewStore(workerDB).WithDispatchRevision(bucketMutationFixtureRevision).WithReadBudgetConnector(func(ctx context.Context, binding identity.CloudAccountBinding, beforeRead func(context.Context, bool) error) (provider.InstanceOperator, error) {
		return cloud.ConnectPublicCloudOperatorWithReadBudget(ctx, binding, profile, workerTransport, beforeRead)
	})
	go func() {
		stopped <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			return cloud.ConnectPublicCloudOperator(ctx, binding, profile, workerTransport)
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("bucket mutation worker did not stop")
		}
	})
	return func(id string) {
		t.Helper()
		waitPITRDone(t, db, id)
		var conflict bool
		err := db.QueryRowContext(t.Context(), `SELECT is_called FROM fixture_bucket_confirmation_conflict`).Scan(&conflict)
		if err != nil || !conflict || !fault.replyLost.Load() || settingReads.Load() != 1 {
			t.Fatalf("bucket confirmation recovery: conflict=%t lost_reply=%t provider_reads=%d err=%v", conflict, fault.replyLost.Load(), settingReads.Load(), err)
		}
	}
}

func submitFixtureBucketVersioning(t *testing.T, app http.Handler, project, key, revision string, input operations.BucketVersioningInput, expected int) operations.Operation {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return submitFixtureBucketSetting(t, app, project, "versioning", key, revision, body, expected)
}

func submitFixtureBucketSetting(t *testing.T, app http.Handler, project, setting, key, revision string, body []byte, expected int) operations.Operation {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/tenants/tenant/projects/"+project+"/object-buckets/"+setting, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bucketVersionActor)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	req.Header.Set("If-Match", `"`+revision+`"`)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	if w.Code != expected {
		t.Fatalf("%s: HTTP %d, expected %d: %s", key, w.Code, expected, w.Body)
	}
	var result operations.Operation
	if expected == http.StatusAccepted {
		testsupport.DecodeProjectData(t, w, &result)
	}
	return result
}

func submitBucketVersioningCLI(t *testing.T, server *httptest.Server, input operations.BucketVersioningInput) operations.Operation {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), []string{"set-bucket-versioning", "tenant", "project", "--idempotency-key", "enable", "--if-match", "1"},
		server.URL, bucketVersionActor, bytes.NewReader(body), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var result operations.Operation
	if err := json.Unmarshal(output.Bytes(), &result); err != nil || result.ID == "" || result.Action != "set-bucket-versioning" {
		t.Fatalf("invalid versioning CLI receipt: %s %v", output.String(), err)
	}
	return result
}
