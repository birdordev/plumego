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
	"slices"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	cloudservice "with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

const instanceResizeActor = "fixture-instance-resize-operator-token"
const instanceResizeReviewer = "fixture-instance-resize-reviewer-token"
const instanceResizeWorkerRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestAcceptanceInstanceResizeEvidenceWorkerMigration(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, migration := range []struct{ version, dropColumns string }{
		{operations.InstanceResizeEvidenceMigration, `ALTER TABLE cmp_instance_resize_intents DROP COLUMN previous_request_id`},
		{operations.InstanceResizeAuditMigration, `ALTER TABLE cmp_instance_resize_intents DROP COLUMN audit_marker, DROP COLUMN audit_dispatched_at`},
		{operations.InstanceResizeAlibabaTokenMigration, ""},
		{operations.InstanceResizeHuaweiTraceMigration, `ALTER TABLE cmp_instance_resize_intents DROP COLUMN huawei_trace_request_id, DROP COLUMN huawei_trace_accepted_at`},
	} {
		if migration.dropColumns != "" {
			if _, err := db.ExecContext(ctx, migration.dropColumns); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM cmp_migrations WHERE version=$1`, migration.version); err != nil {
			t.Fatal(err)
		}
		if err := cloudservice.RunWorker(ctx, db, cloudservice.WorkerConfig{}); err == nil ||
			err.Error() != "instance operation observation schema is unavailable; run cloud-manager migrate" {
			t.Fatalf("worker started without migration %s: %v", migration.version, err)
		}
		if err := cloudmanager.MigrateCloudManagerSchema(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if err := cloudservice.RunWorker(ctx, db, cloudservice.WorkerConfig{}); err == nil || err.Error() != "cannot open profile" {
		t.Fatalf("worker did not reach credential loading after migration: %v", err)
	}
}

func TestAcceptancePublicCloudInstanceResize(t *testing.T) {
	for _, target := range []struct{ vendor, account, region, id, original, target string }{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", "ins-fixture", "S5.MEDIUM4", "S5.LARGE8"},
		{provider.AlibabaECS, "1000000000000002", "cn-hangzhou", "i-fixture", "ecs.g6.large", "ecs.g6.xlarge"},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", "30000000-0000-4000-8000-000000000010", "c6.large.2", "c6.xlarge.2"},
	} {
		t.Run(target.vendor, func(t *testing.T) {
			t.Parallel()
			f := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: target.vendor, account: target.account, region: target.region},
				id: target.id, original: target.original, target: target.target}
			testPublicCloudInstanceResize(t, f)
		})
	}
}

func TestAcceptanceHuaweiInstanceResizeReceiptLoss(t *testing.T) {
	f := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS,
		account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
		id: "30000000-0000-4000-8000-000000000010", original: "c6.large.2", target: "c6.xlarge.2", huaweiLoseBody: true}
	testPublicCloudInstanceResize(t, f)
}

func TestAcceptanceHuaweiInstanceResizeNoReceipt(t *testing.T) {
	f := &instanceResizeFixture{vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS,
		account: "1234567890abcdef1234567890abcdef", region: "cn-north-4"},
		id: "30000000-0000-4000-8000-000000000010", original: "c6.large.2", target: "c6.xlarge.2", huaweiLoseHeaders: true}
	testPublicCloudInstanceResize(t, f)
}

func testPublicCloudInstanceResize(t *testing.T, f *instanceResizeFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	if f.vendor == provider.TencentCVM || f.vendor == provider.AlibabaECS {
		var wantPrevious string
		if f.vendor == provider.TencentCVM {
			wantPrevious = historicalTencentResizeReceipt
		}
		f.checkResizeDispatch = func(ctx context.Context, marker string) {
			var previous, storedMarker string
			var dispatchedAt time.Time
			err := db.QueryRowContext(ctx, `SELECT i.previous_request_id,i.audit_marker,i.audit_dispatched_at FROM cmp_instance_resize_intents i
				JOIN cmp_instance_operations o USING(operation_id)
				WHERE o.external_id=$1 AND (o.status, o.outcome_reason)=('applying','dispatch_recorded')`, f.id).
				Scan(&previous, &storedMarker, &dispatchedAt)
			if err != nil || previous != wantPrevious || storedMarker != marker || dispatchedAt.IsZero() {
				t.Errorf("resize audit evidence was not committed before dispatch: %v", err)
			}
		}
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region, volume: "seed-disk", id: "seed-snapshot", class: "standard"},
		f.remoteIdentity(), instanceResizeActor, instanceResizeReviewer)
	pitrExec(t, db, `INSERT INTO cmp_account_operation_rollouts(tenant_id,account_id,revision,rules)
		VALUES ('tenant',$1,1,jsonb_build_array(jsonb_build_object('region',$2::text,'action','resize-instance')))`, f.vendor, f.region)
	ops, assets := operations.NewStore(db), inventory.NewStore(db)
	installComputeConfirmationConflict(t, db)
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	var loseConfirmationReply atomic.Bool
	connect := startInstanceResizeWorker(t, operations.NewStore(workerDB).WithDispatchRevision(instanceResizeWorkerRevision), f, func() {
		if loseConfirmationReply.Swap(false) {
			fault.armed.Store(true)
		}
	})
	client, err := connect(ctx, identity.CloudAccountBinding{Provider: f.vendor, RemoteIdentity: f.remoteIdentity()})
	if err != nil {
		t.Fatal(err)
	}
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.Instance}
	scan, err := assets.ClaimWithCredentialRevision(ctx, key, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, done, err := assets.ScanPage(ctx, scan, client); err != nil || !done {
		t.Fatalf("discovery did not finish: done=%v err=%v", done, err)
	}

	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	project := identity.Scope{Tenant: "tenant", Project: "project"}
	list := inventory.Query{Tenant: project.Tenant, Project: project.Project, Kind: provider.Instance, Search: f.original, Limit: 10}
	asset, err := assets.List(ctx, instanceResizeActor, list)
	if err != nil || len(asset.Items) != 1 || asset.Items[0].InstanceType != f.original {
		t.Fatalf("instance type was not discovered and searchable: %+v %v", asset, err)
	}
	input := operations.InstanceResizeInput{Account: f.vendor, Region: f.region, AssetID: f.id, CurrentType: f.original,
		TargetType: f.target, AcceptAutoStart: f.vendor == provider.TencentCVM}
	submit := func(project, idempotency, revision string, payload operations.InstanceResizeInput, expected int) operations.Operation {
		t.Helper()
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/tenants/tenant/projects/"+project+"/instances/resize", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+instanceResizeActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", idempotency)
		req.Header.Set("If-Match", `"`+revision+`"`)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != expected {
			t.Fatalf("%s: HTTP %d, expected %d: %s", idempotency, w.Code, expected, w.Body)
		}
		var op operations.Operation
		if expected == http.StatusAccepted {
			testsupport.DecodeProjectData(t, w, &op)
			if op.Action != "resize-instance" || op.ResourceKind != provider.Instance || op.Status != "awaiting_approval" {
				t.Fatalf("unexpected receipt: %+v", op)
			}
		}
		return op
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := ops.Approve(ctx, instanceResizeReviewer, project, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, status string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, ops, project, instanceResizeActor, op.ID, status, true)
	}

	submit("other", "wrong-project", "1", input, http.StatusForbidden)
	submit("project", "stale-ownership", "2", input, http.StatusPreconditionFailed)
	mismatch := input
	mismatch.CurrentType = "stale.fixture.type"
	submit("project", "stale-type", "1", mismatch, http.StatusPreconditionFailed)
	mismatch = input
	mismatch.AcceptAutoStart = !mismatch.AcceptAutoStart
	submit("project", "incorrect-auto-start-consent", "1", mismatch, http.StatusBadRequest)

	disabled := submit("project", "disabled", "1", input, http.StatusAccepted)
	approve(disabled)
	if op := wait(disabled, "failed"); op.OutcomeReason != "instance_resize_disabled" || f.sends.Load() != 0 {
		t.Fatalf("disabled operation dispatched: %+v", op)
	}
	f.enabled.Store(true)
	f.prepaid.Store(true)
	prepaid := submit("project", "prepaid", "1", input, http.StatusAccepted)
	approve(prepaid)
	if op := wait(prepaid, "failed"); op.OutcomeReason != "instance_resize_preconditions_unconfirmed" || f.sends.Load() != 0 {
		t.Fatalf("prepaid operation dispatched: %+v", op)
	}
	f.prepaid.Store(false)

	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, instanceResizeWorkerRevision)
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(local.Close)
	testInstanceResizeOptions(t, db, local, f, connect)
	f.optionsUnavailable.Store(true)
	unavailable := submit("project", "remote-option-no-longer-available", "2", input, http.StatusAccepted)
	approve(unavailable)
	if op := wait(unavailable, "failed"); op.OutcomeReason != "instance_resize_preconditions_unconfirmed" || f.sends.Load() != 0 {
		t.Fatalf("unavailable option dispatched: %+v", op)
	}
	f.optionsUnavailable.Store(false)
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := commands.RunOperationsClient(ctx, []string{"resize-instance", "tenant", "project", "--idempotency-key", "resize", "--if-match", "2"},
		local.URL, instanceResizeActor, bytes.NewReader(body), &output, local.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var op operations.Operation
	if err := json.Unmarshal(output.Bytes(), &op); err != nil || op.Status != "awaiting_approval" || op.ID == "" {
		t.Fatalf("unexpected CLI receipt: %s %v", output.String(), err)
	}
	if _, err := ops.Approve(ctx, instanceResizeActor, project, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved own resize: %v", err)
	}
	if replay := submit("project", "resize", "2", input, http.StatusAccepted); replay.ID != op.ID || f.sends.Load() != 0 {
		t.Fatalf("wrong replay or write before independent approval: %+v", replay)
	}
	mismatch = input
	mismatch.TargetType = "other.fixture.type"
	submit("project", "resize", "2", mismatch, http.StatusConflict)
	power := operations.Input{Account: f.vendor, Region: f.region, AssetID: f.id, Action: "start"}
	if _, err := ops.Submit(ctx, instanceResizeActor, project, "blocked-power", 2, power); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("power change could cross resize reservation: %v", err)
	}
	staleScan, err := assets.ClaimWithCredentialRevision(ctx, key, time.Minute, 2)
	if err != nil {
		t.Fatal(err)
	}
	f.pending.Store(!f.huaweiLoseHeaders)
	f.loseReply.Store(f.vendor != provider.HuaweiECS)
	f.tencentHistoricalJob.Store(f.vendor == provider.TencentCVM)
	if f.huaweiLoseBody {
		f.auditMode.Store(fixtureHuaweiTraceForeign)
	}
	approve(op)
	if f.huaweiLoseHeaders {
		pending := wait(op, "needs_review")
		waitPITRDone(t, db, op.ID)
		if pending.ProviderRequestID != "" || pending.OutcomeReason != "instance_resize_requires_evidence" ||
			f.sends.Load() != 1 || f.auditReads.Load() != 0 || f.jobReads.Load() != 0 {
			t.Fatalf("resize without response headers bypassed review: %+v", pending)
		}
		return
	}
	observing := wait(op, "observing")
	wantReceipt := ""
	if f.vendor == provider.HuaweiECS && !f.huaweiLoseBody {
		wantReceipt = instanceResizeReceipt
	}
	if observing.ProviderRequestID != wantReceipt || f.sends.Load() != 1 {
		t.Fatalf("unexpected observation receipt: %+v, sends=%d", observing, f.sends.Load())
	}
	if f.huaweiLoseBody {
		assertHuaweiResizeTraceReceipt(t, db, observing.ID)
	}
	if f.loseReply.Load() || f.huaweiLoseBody {
		waitPendingCloudObservation(t, db, op.ID)
		switch f.vendor {
		case provider.TencentCVM:
			f.tencentForeignJob.Store(true)
		case provider.AlibabaECS:
			f.auditMode.Store(fixtureAlibabaAuditForeign)
		}
		f.wrongRead.Store(false)
		f.pending.Store(false)
		if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET max_attempts=attempts+1 WHERE id=$1 AND status='queued'`, op.ID); err != nil {
			t.Fatal(err)
		}
		waitPITRDone(t, db, op.ID)
		pending, err := ops.Get(ctx, instanceResizeActor, project, op.ID)
		if err != nil || pending.Status != "needs_review" || pending.ProviderRequestID != "" || f.sends.Load() != 1 {
			t.Fatalf("uncorrelated resize had status=%q reason=%q sends=%d err=%v",
				pending.Status, pending.OutcomeReason, f.sends.Load(), err)
		}
		if f.auditReads.Load() == 0 {
			t.Fatal("uncorrelated resize was not checked against provider audit")
		}
		if _, err := ops.Resolve(ctx, instanceResizeReviewer, project, op.ID, operations.Resolution{Decision: "succeeded", EvidenceRef: "fixture/manual"}); !errors.Is(err, operations.ErrConflict) {
			t.Fatalf("manual success bypassed evidence: %v", err)
		}
		f.tencentHistoricalJob.Store(false)
		f.tencentForeignJob.Store(false)
		f.auditMode.Store(0)
		f.wrongRead.Store(false)
		loseConfirmationReply.Store(true)
		f.pending.Store(false)
		retryNameChangeObservation(t, ops, project, instanceResizeReviewer, op.ID)
	} else {
		waitPendingCloudObservation(t, db, op.ID)
		if f.jobReads.Load() == 0 {
			t.Fatal("resize polled without reading the Huawei task")
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_inventory_objects SET status='RESIZE' WHERE external_id=$1`, f.id); err != nil {
			t.Fatal(err)
		}
		for _, jobType := range []string{"deleteVMs", ""} {
			f.huaweiDirectJobType.Store(&jobType)
			if !f.pending.Swap(false) {
				retryFixtureObservation(t, ops, project, instanceResizeReviewer, op.ID, "fixture/recheck-resize-job-type")
			}
			waitPITRDone(t, db, op.ID)
			pending, err := ops.Get(ctx, instanceResizeActor, project, op.ID)
			if err != nil || pending.Status != "needs_review" || pending.OutcomeReason != "instance_resize_requires_evidence" ||
				pending.ProviderRequestID != instanceResizeReceipt || f.sends.Load() != 1 {
				t.Fatalf("resize job type %q yielded state=%q reason=%q sends=%d err=%v",
					jobType, pending.Status, pending.OutcomeReason, f.sends.Load(), err)
			}
		}
		f.huaweiDirectJobType.Store(nil)
		loseConfirmationReply.Store(true)
		retryFixtureObservation(t, ops, project, instanceResizeReviewer, op.ID, "fixture/confirmed-resize-job-type")
	}

	done := wait(op, "succeeded")
	waitPITRDone(t, db, op.ID)
	var conflict bool
	if err := db.QueryRowContext(ctx, `SELECT is_called FROM fixture_compute_confirmation_conflict`).Scan(&conflict); err != nil || !conflict || !fault.replyLost.Load() {
		t.Fatalf("instance resize recovery: conflict=%t lost_reply=%t err=%v", conflict, fault.replyLost.Load(), err)
	}
	intent := done.InstanceResizeIntent
	if intent == nil || intent.CurrentType != f.original || intent.TargetType != f.target ||
		intent.AcceptAutoStart != input.AcceptAutoStart || intent.OwnershipRevision != 2 || f.sends.Load() != 1 {
		t.Fatalf("wrong persisted intent or repeated write: %+v, sends=%d", intent, f.sends.Load())
	}
	if done.ProviderRequestID != instanceResizeReceipt {
		t.Fatalf("resize job receipt was not recorded: %q", done.ProviderRequestID)
	}
	rollout, err := ops.ProjectRollout(ctx, instanceResizeReviewer, project)
	if err != nil || len(rollout.Accounts) != 1 || rollout.Accounts[0].Account != f.vendor || done.RolloutBinding == nil ||
		done.RolloutBinding.Destination != rollout.Accounts[0].Version() {
		t.Fatalf("resize did not retain its policy and credential revisions: %+v, snapshot=%+v, err=%v", done.RolloutBinding, rollout, err)
	}
	wantReason := "instance_type_observed"
	if f.loseReply.Load() || f.huaweiLoseBody {
		wantReason = "instance_type_observed_from_audit"
	}
	if done.OutcomeReason != wantReason {
		t.Fatalf("resize settlement reason = %q, want %q", done.OutcomeReason, wantReason)
	}
	verifyFixtureInstanceResizeRelease(t, local, f, done)
	switch f.vendor {
	case provider.TencentCVM:
		testTencentResizeObservationEvidence(t, db, f, client, done)
	case provider.AlibabaECS:
		testAlibabaResizeObservationEvidence(t, db, f, client, done)
	case provider.HuaweiECS:
		if f.huaweiLoseBody {
			testHuaweiResizeObservationEvidence(t, db, f, client, done)
		} else if f.auditReads.Load() != 0 {
			t.Fatal("native job receipt unexpectedly required CTS")
		}
	}
	if _, _, err := assets.ScanPage(ctx, staleScan, staleAssetDiscovery{item: provider.Object{ID: f.id, InstanceType: f.original}}); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("pre-resize scan was not fenced: %v", err)
	}
	list.Search = f.target
	current, err := assets.List(ctx, instanceResizeActor, list)
	if err != nil || len(current.Items) != 1 || current.Items[0].InstanceType != f.target || current.Items[0].Status != f.observedState() {
		t.Fatalf("resize inventory not reconciled: %+v %v", current, err)
	}
	history, err := assets.History(ctx, instanceResizeActor, list)
	if err != nil || !slices.ContainsFunc(history.Items, func(item inventory.Change) bool {
		return item.PreviousInstanceType == f.original && item.InstanceType == f.target
	}) {
		t.Fatalf("resize inventory history missing: %+v %v", history, err)
	}
	assertInstanceResizePublication(t, db, op.ID)
}

func testTencentResizeObservationEvidence(t *testing.T, db *sql.DB, f *instanceResizeFixture, client *publiccloud.Client, done operations.Operation) {
	t.Helper()
	scope := provider.Scope{Provider: f.vendor, RemoteIdentity: f.remoteIdentity(), Region: f.region, Kind: provider.Instance}
	change := provider.InstanceResize{ID: f.id, CurrentType: f.original, TargetType: f.target, AcceptAutoStart: true}
	auditReads := f.auditReads.Load()
	for _, tc := range []struct {
		name, request, previous string
		result                  provider.ActionResult
	}{
		{"original receipt without a baseline", instanceResizeReceipt, "", provider.ActionSucceeded},
		{"different receipt", "fixture-different-request", historicalTencentResizeReceipt, provider.ActionPending},
		{"reused receipt", instanceResizeReceipt, instanceResizeReceipt, ""},
		{"legacy operation with neither identifier", "", "", ""},
		{"legacy operation with only an earlier request", "", historicalTencentResizeReceipt, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := client.ObserveInstanceResize(t.Context(), scope, change, provider.InstanceResizeEvidence{
				RequestID: tc.request, PreviousRequestID: tc.previous,
			})
			if tc.result == "" {
				if got != (provider.InstanceResizeObservation{}) || !provider.IsFailure(err, provider.InvalidResponse) {
					t.Fatalf("unverified resize result: %+v %v", got, err)
				}
				return
			}
			if err != nil || got.Result != tc.result || (tc.result == provider.ActionSucceeded && got.RequestID != instanceResizeReceipt) {
				t.Fatalf("observed resize result: %+v %v", got, err)
			}
		})
	}
	if f.auditReads.Load() != auditReads {
		t.Fatal("native or legacy receipt checks unexpectedly queried CloudAudit")
	}
	var evidence provider.InstanceResizeEvidence
	if err := db.QueryRowContext(t.Context(), `SELECT audit_marker,audit_dispatched_at FROM cmp_instance_resize_intents WHERE operation_id=$1`, done.ID).
		Scan(&evidence.AuditMarker, &evidence.DispatchedAt); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mode uint32
		kind provider.FailureKind
	}{
		{"missing audit event", fixtureResizeAuditMissing, ""},
		{"unreadable audit trail", fixtureResizeAuditDenied, provider.Unauthorized},
		{"multiple audit events", fixtureResizeAuditMultiple, provider.InvalidResponse},
		{"different audit account", fixtureResizeAuditWrongAccount, ""},
		{"different audit target", fixtureResizeAuditWrongTarget, ""},
		{"different audit region", fixtureResizeAuditWrongRegion, ""},
		{"old audit event", fixtureResizeAuditOldEvent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.auditMode.Store(tc.mode)
			defer f.auditMode.Store(0)
			got, err := client.ObserveInstanceResize(t.Context(), scope, change, evidence)
			if got.Result != provider.ActionPending || got.RequestID != "" ||
				(tc.kind == "" && err != nil) || (tc.kind != "" && !provider.IsFailure(err, tc.kind)) {
				t.Fatalf("unverified audit evidence yielded %+v %v", got, err)
			}
		})
	}
	got, err := client.ObserveInstanceResize(t.Context(), scope, change, evidence)
	if err != nil || got.Result != provider.ActionSucceeded || got.RequestID != instanceResizeReceipt {
		t.Fatalf("matching audit without a previous request yielded %+v %v", got, err)
	}
	assertResizeAuditSanitized(t, db, done, evidence.AuditMarker)
}

func assertResizeAuditSanitized(t *testing.T, db *sql.DB, done operations.Operation, marker string) {
	t.Helper()
	operation, err := json.Marshal(done)
	if err != nil || bytes.Contains(operation, []byte(marker)) || bytes.Contains(operation, []byte(fixtureResizeAuditPrivateValue)) {
		t.Fatal("operation exposed private audit fields")
	}
	var leaked bool
	err = db.QueryRowContext(t.Context(), `SELECT EXISTS (
		SELECT 1 FROM cmp_operation_event_outbox AS box JOIN cmp_instance_operation_events ev ON ev.event_id=box.sequence
		WHERE ev.operation_id=$1 AND (position($2 in convert_from(box.body,'UTF8'))>0 OR position($3 in convert_from(box.body,'UTF8'))>0)
	) OR EXISTS (
		SELECT 1 FROM cmp_project_audit a WHERE a.subject_id=$1
		AND (position($2 in to_jsonb(a)::text)>0 OR position($3 in to_jsonb(a)::text)>0)
		)`, done.ID, marker, fixtureResizeAuditPrivateValue).Scan(&leaked)
	if err != nil || leaked {
		t.Fatalf("audit fields were exposed in local event or audit output: %v", err)
	}
}

func startInstanceResizeWorker(t *testing.T, store operations.Store, f *instanceResizeFixture, onConnected func()) func(context.Context, identity.CloudAccountBinding) (*publiccloud.Client, error) {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.handle(t, w, r) }))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, server.Client().Transport}
	connect := func(ctx context.Context, binding identity.CloudAccountBinding) (*publiccloud.Client, error) {
		config := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}}
		if f.enabled.Load() {
			config.InstanceResizeSizes = []string{f.target}
		}
		if f.vendor == provider.HuaweiECS {
			config.ProjectID, config.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
		} else {
			config.AccessKeyID, config.AccessKeySecret, config.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
		}
		client, err := publiccloud.Connect(ctx, binding.Provider, config, transport)
		if err != nil {
			return nil, err
		}
		if client.Identity() != binding.RemoteIdentity {
			return nil, identity.ErrForbidden
		}
		return client, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := connect(ctx, binding)
			if err != nil {
				return nil, err
			}
			onConnected()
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
			t.Error("instance resize worker did not stop")
		}
	})
	return connect
}

func installComputeConfirmationConflict(t *testing.T, db *sql.DB) {
	t.Helper()
	pitrExec(t, db, `CREATE SEQUENCE fixture_compute_confirmation_conflict;
		CREATE SEQUENCE fixture_volume_detach_confirmation_conflict;
		CREATE FUNCTION fixture_compute_confirmation_retry() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.action='detach-volume' AND NEW.outcome_reason='volume_relationship_confirmed'
				AND NOT (SELECT is_called FROM fixture_volume_detach_confirmation_conflict) THEN
				PERFORM nextval('fixture_volume_detach_confirmation_conflict');
				RAISE EXCEPTION 'fixture volume detach serialization failure' USING ERRCODE='40001';
			ELSIF NEW.action IN ('resize-instance','attach-volume')
				AND NEW.outcome_reason IN ('instance_type_observed','instance_type_observed_from_audit','volume_relationship_confirmed')
				AND NOT (SELECT is_called FROM fixture_compute_confirmation_conflict) THEN
				PERFORM nextval('fixture_compute_confirmation_conflict');
				RAISE EXCEPTION 'fixture compute confirmation serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_compute_confirmation_retry BEFORE UPDATE OF outcome_reason ON cmp_instance_operations
			FOR EACH ROW EXECUTE FUNCTION fixture_compute_confirmation_retry();`)
}

func assertInstanceResizePublication(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var eventCount, auditCount int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_operation_event_outbox AS box JOIN cmp_instance_operation_events AS ev ON ev.event_id=box.sequence
		 WHERE ev.operation_id=$1 AND box.event_type='instance.operation.succeeded'),
		(SELECT count(*) FROM cmp_project_audit WHERE subject_id=$1 AND category='operation' AND action='resize-instance' AND outcome='succeeded')`,
		id).Scan(&eventCount, &auditCount)
	if err != nil || eventCount != 1 || auditCount != 1 {
		t.Fatalf("instance resize outbox=%d audit=%d err=%v", eventCount, auditCount, err)
	}
}
