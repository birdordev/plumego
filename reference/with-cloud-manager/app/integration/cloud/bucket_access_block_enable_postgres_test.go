package cloudtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceBucketPublicAccessBlockEnable(t *testing.T) {
	for _, f := range bucketMutationFixtures() {
		t.Run(f.command, func(t *testing.T) {
			t.Parallel()
			testBucketPublicAccessBlockEnable(t, f)
		})
	}
}

func testBucketPublicAccessBlockEnable(t *testing.T, f *bucketFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), bucketVersionActor, bucketVersionApprover)
	var writes, nativeState atomic.Int32
	var loseReceipt atomic.Bool
	var otherBucket string
	if f.vendor == provider.AlibabaECS {
		otherBucket = strings.Replace(f.name, "first", "second", 1)
		f.names = []string{f.name, otherBucket}
	}
	configureBucketBlockFixture(t, f, &writes, &nativeState, &loseReceipt)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serveBuckets(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	profile := writeFixtureBucketProfile(t, f, "fixture/snapshot-delete", publiccloud.Config{AllowBucketPublicAccessBlockEnable: true})
	id := f.name + "@" + fixtureBucketOld
	run := func(args ...string) {
		t.Helper()
		if err := cloud.RunPublicCloud(ctx, db, args, f.vendor, profile, transport); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func() { run("refresh-"+f.command+"-bucket-public-access-block", "tenant", f.vendor, id) }
	run("scan-"+f.command, "tenant", f.vendor, "global", "object-bucket")
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	current := provider.BucketPublicAccessBlockDisabled
	if f.vendor == provider.HuaweiECS {
		current = provider.BucketPublicAccessBlockPartial
	}
	input := operations.BucketPublicAccessBlockInput{Account: f.vendor, AssetID: id, Current: current}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(project, key, revision string, status int) operations.Operation {
		t.Helper()
		return submitFixtureBucketSetting(t, api, project, "public-access-block", key, revision, body, status)
	}
	if f.vendor == provider.TencentCVM {
		submit("project", "unsupported", "1", http.StatusBadRequest)
		return
	}
	submit("project", "unobserved", "1", http.StatusPreconditionFailed)
	refresh()
	bucketSweepSQL(t, db, `INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,interval_seconds,enabled)
		VALUES ('tenant',$1,'global','object-bucket-public-access-block',600,true)`, f.vendor)
	opened := readBucketBlockRemediationAlert(t, db, api, "open")
	submit("other", "wrong-project", "1", http.StatusForbidden)
	submit("project", "wrong-revision", "2", http.StatusPreconditionFailed)
	malformed := []byte(strings.TrimSuffix(string(body), "}") + `,"target_state":"disabled"}`)
	submitFixtureBucketSetting(t, api, "project", "public-access-block", "client-target", "1", malformed, http.StatusBadRequest)

	ops := operations.NewStore(db)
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
	cancel := submit("project", "cancel-queued", "1", http.StatusAccepted)
	approve(cancel)
	if canceled, err := ops.CancelBeforeDispatch(ctx, bucketVersionActor, scope, cancel.ID); err != nil || canceled.OutcomeReason != "canceled_before_dispatch" {
		t.Fatalf("queued block could not be canceled: %v", err)
	}
	assertRecovered := startBucketMutationFixtureWorker(t, db, profile, "publicAccessBlock", transport, &writes)
	drift := submit("project", "native-drift", "1", http.StatusAccepted)
	nativeState.Store(1)
	approve(drift)
	if failed := wait(drift, "failed"); failed.OutcomeReason != "bucket_public_access_block_preconditions_unconfirmed" || writes.Load() != 0 {
		t.Fatal("native state drift reached PUT")
	}
	nativeState.Store(0)
	rebuilt := submit("project", "recreated-bucket", "1", http.StatusAccepted)
	f.recreated.Store(true)
	approve(rebuilt)
	if failed := wait(rebuilt, "failed"); failed.OutcomeReason != "bucket_public_access_block_preconditions_unconfirmed" || writes.Load() != 0 {
		t.Fatal("the original bucket intent reached a new incarnation")
	}
	f.recreated.Store(false)

	local := httptest.NewTLSServer(api)
	t.Cleanup(local.Close)
	var output bytes.Buffer
	if err := commands.RunOperationsClient(ctx, []string{"enable-bucket-public-access-block", "tenant", "project", "--idempotency-key", "enable", "--if-match", "1"},
		local.URL, bucketVersionActor, bytes.NewReader(body), &output, local.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var op operations.Operation
	if err := json.Unmarshal(output.Bytes(), &op); err != nil || op.ID == "" || op.Action != "enable-bucket-public-access-block" {
		t.Fatalf("invalid block CLI receipt: %v", err)
	}
	if replay := submit("project", "enable", "1", http.StatusAccepted); replay.ID != op.ID {
		t.Fatal("same key allocated another operation")
	}
	if _, err := ops.Approve(ctx, bucketVersionActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester was able to approve: %v", err)
	}
	submit("project", "parallel-enable", "1", http.StatusConflict)
	approve(op)
	done := wait(op, "succeeded")
	confirmBucketBlockEnable(t, done, f.location, current, true)
	checkBucketSettingEvidence(t, db, f, done, profile, transport, "")
	assertRecovered(op.ID)
	if writes.Load() != 1 {
		t.Fatal("confirmation retry repeated the write")
	}
	expectedFresh := int64(1)
	if otherBucket != "" {
		if active := readBucketBlockRemediationAlert(t, db, api, "active"); active.ID != opened.ID {
			t.Fatal("unobserved sibling bucket lost its account alert")
		}
		run("refresh-"+f.command+"-bucket-public-access-block", "tenant", f.vendor, otherBucket+"@"+fixtureBucketOld)
		expectedFresh++
	}
	if closed := readBucketBlockRemediationAlert(t, db, api, "resolved"); closed.ID != opened.ID || closed.ResolutionReason != "aligned" {
		t.Fatalf("remediation did not close the original alert: %+v", closed)
	}
	submit("project", "already-enabled", "1", http.StatusPreconditionFailed)
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET topic='cmp.instance.v1' WHERE id=$1`, op.ID); err == nil {
		t.Fatal("legacy topic accepted a public access block task")
	}

	nativeState.Store(0)
	refresh()
	loseReceipt.Store(true)
	unknown := submit("project", "lost-receipt", "1", http.StatusAccepted)
	approve(unknown)
	if pending := wait(unknown, "needs_review"); pending.ProviderRequestID != "" || writes.Load() != 2 {
		t.Fatal("lost receipt was not retained for independent observation")
	}
	if _, err := ops.Resolve(ctx, bucketVersionApprover, scope, unknown.ID, operations.Resolution{Decision: "succeeded", EvidenceRef: "fixture/manual"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed vendor observation: %v", err)
	}
	nativeState.Store(1)
	retryNameChangeObservation(t, ops, scope, bucketVersionApprover, unknown.ID)
	confirmBucketBlockEnable(t, wait(unknown, "succeeded"), f.location, current, false)
	if writes.Load() != 2 {
		t.Fatal("read-only observation repeated the mutation")
	}
	var snapshot inventory.BucketPublicAccessBlockSnapshot
	path := "/v1/tenants/tenant/projects/project/assets/object-buckets/" + url.PathEscape(id) + "/public-access-block?account=" + url.QueryEscape(f.vendor)
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, bucketVersionActor, "", "", http.StatusOK), &snapshot)
	if snapshot.State != provider.BucketPublicAccessBlockEnabled {
		t.Fatal("successful observation did not publish a new bucket snapshot")
	}
	var report inventory.BucketProtectionReport
	path = "/v1/tenants/tenant/projects/project/governance/bucket-protection?finding=public_access_block_incomplete"
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, http.MethodGet, path, bucketVersionActor, "", "", http.StatusOK), &report)
	if len(report.Items) != 0 || report.Summary.PublicAccessBlock.Flagged != 0 || report.Summary.PublicAccessBlock.Fresh != expectedFresh {
		t.Fatalf("governance findings did not reflect the updated block state: %+v", report)
	}
	var events int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox b JOIN cmp_instance_operation_events e ON (e.event_id=b.sequence)
		WHERE e.operation_id IN ($1,$2) AND b.event_type='object-bucket.operation.succeeded'`, op.ID, unknown.ID).Scan(&events); err != nil || events != 2 {
		t.Fatalf("unexpected terminal event count %d: %v", events, err)
	}
}

func confirmBucketBlockEnable(t *testing.T, op operations.Operation, location string, current provider.BucketPublicAccessBlock, hasReceipt bool) {
	t.Helper()
	intent := op.BucketPublicAccessBlockIntent
	if op.OutcomeReason != "bucket_public_access_block_observed" || intent == nil || intent.Location != location || intent.Current != current ||
		intent.Target != provider.BucketPublicAccessBlockEnabled || (op.ProviderRequestID != "") != hasReceipt {
		t.Fatalf("invalid public access block readback: %+v", op)
	}
}

func configureBucketBlockFixture(t *testing.T, f *bucketFixture, writes, nativeState *atomic.Int32, loseReceipt *atomic.Bool) {
	t.Helper()
	const start = "<PublicAccessBlockConfiguration>"
	const end = "</PublicAccessBlockConfiguration>"
	before, after, receipt := "<BlockPublicAccess>false</BlockPublicAccess>", "<BlockPublicAccess>true</BlockPublicAccess>", "X-Oss-Request-Id"
	if f.vendor == provider.HuaweiECS {
		before = "<BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>false</IgnorePublicAcls><BlockPublicPolicy>false</BlockPublicPolicy><RestrictPublicBuckets>false</RestrictPublicBuckets>"
		after = strings.ReplaceAll(before, "false", "true")
		receipt = "X-Obs-Request-Id"
	}
	f.settingFault = func(w http.ResponseWriter, r *http.Request, name string) bool {
		if r.URL.RawQuery != "publicAccessBlock" {
			return false
		}
		body := before
		switch nativeState.Load() {
		case 1:
			body = after
		case 2:
			body = "<Unrecognized/>"
		}
		if name != f.name {
			body = after
		}
		w.Header().Set("Content-Type", "application/xml")
		if _, err := io.WriteString(w, start+body+end); err != nil {
			t.Error(err)
		}
		return true
	}
	f.putPublicAccessBlock = func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		name, _, _ := strings.Cut(r.Host, ".")
		if err != nil || name != f.name || string(body) != start+after+end || r.Header.Get("Content-Type") != "application/xml" {
			t.Errorf("invalid native public access block document: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writes.Add(1)
		if loseReceipt.Load() {
			nativeState.Store(2)
			panic(http.ErrAbortHandler)
		}
		nativeState.Store(1)
		w.Header().Set(receipt, "fixture-block-receipt")
		w.WriteHeader(http.StatusOK)
	}
}
