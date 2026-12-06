package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceHuaweiDatabaseManualBackup(t *testing.T) {
	runHuaweiDatabaseManualBackupCases(t, false)
}

func runHuaweiDatabaseManualBackupCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	for _, source := range []struct{ engine, id string }{
		{"mysql", "97000000000040008000000000000001in01"},
		{"postgresql", "97000000000040008000000000000001in03"},
		{"sqlserver", "97000000000040008000000000000001in04"},
	} {
		t.Run(source.engine, func(t *testing.T) {
			t.Parallel()
			f := &huaweiDatabaseBackupFixture{
				vpcCreationFixture: vpcCreationFixture{vendor: provider.HuaweiECS, region: "cn-north-4", account: "1234567890abcdef1234567890abcdef"},
				engine:             source.engine, instance: source.id,
			}
			checkHuaweiDatabaseManualBackup(t, f, checkSendGuard)
		})
	}
}

func checkHuaweiDatabaseManualBackup(t *testing.T, f *huaweiDatabaseBackupFixture, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), recoveryActor, recoveryReviewer)
	bucketSweepSQL(t, db, `UPDATE cmp_memberships SET role='admin' WHERE tenant_id='tenant' AND principal_id='operator'`)
	bucketSweepSQL(t, db, `WITH target AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'database-instance',1,now()) RETURNING scope_id
	)
	INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,database_instance)
	SELECT scope_id,$3,'fixture-primary','ACTIVE',1,jsonb_build_object('product','huawei-rds','engine',$4::text) FROM target`,
		f.vendor, f.region, f.instance, f.engine)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	if checkSendGuard {
		verifyDatabaseBackupWriteBlocked(t, db, &f.vpcCreationFixture, f.instance, transport, f.writes.Load)
		return
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := recoveryTestJSON(t, operations.DatabaseBackupInput{Account: f.vendor, Region: f.region, AssetID: f.instance})
	const projects = "/v1/tenants/tenant/projects/"
	submit := func(project, key, revision string, status int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, projects+project+"/databases/backups", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+recoveryActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		if revision != "" {
			req.Header.Set("If-Match", revision)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("backup %s status=%d want=%d body=%s", key, w.Code, status, w.Body)
		}
		var op operations.Operation
		if status == http.StatusAccepted {
			testsupport.DecodeProjectData(t, w, &op)
			if op.Action != "create-database-backup" || op.Status != "awaiting_approval" || op.AssetID != f.instance ||
				w.Header().Get("Location") != projects+project+"/operations/"+op.ID {
				t.Fatalf("wrong backup receipt: %+v", op)
			}
		}
		return op
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, recoveryReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, status string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, recoveryActor, op.ID, status, true)
	}
	submit("other", "wrong-project", `"1"`, http.StatusForbidden)
	submit("project", "wrong-version", `"2"`, http.StatusPreconditionFailed)
	submit("project", "missing-version", "", http.StatusPreconditionFailed)
	cancel := submit("project", "cancel", `"1"`, http.StatusAccepted)
	approve(cancel)
	expectedTopic, expectedAttempts := "cmp.database-backup.huawei.v1", 121
	legacyTopics := []string{"cmp.instance.v1"}
	if f.engine == "sqlserver" {
		expectedTopic, expectedAttempts = "cmp.database-backup.rds.v2", 601
		legacyTopics = append(legacyTopics, "cmp.database-backup.huawei.v1")
	}
	var pool, queueTopic string
	var attempts int
	if err := db.QueryRowContext(ctx, `SELECT p.pool,t.topic,t.max_attempts FROM cmp_operation_tasks t JOIN cmp_operation_worker_pools p ON p.task_id=t.id
		WHERE t.id=$1`, cancel.ID).Scan(&pool, &queueTopic, &attempts); err != nil || pool != "long" || queueTopic != expectedTopic || attempts != expectedAttempts {
		t.Fatalf("unexpected backup queue: pool=%s topic=%s attempts=%d err=%v", pool, queueTopic, attempts, err)
	}
	for _, old := range legacyTopics {
		if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic=$1 WHERE id=$2", old, cancel.ID); err == nil {
			t.Fatalf("legacy queue %s accepted a database backup", old)
		}
	}
	if canceled, err := store.CancelBeforeDispatch(ctx, recoveryActor, scope, cancel.ID); err != nil || canceled.OutcomeReason != "canceled_before_dispatch" {
		t.Fatalf("queued backup was not canceled: %v", err)
	}
	var enabled atomic.Bool
	startHuaweiDatabaseBackupWorker(t, store.WithDispatchRevision(databaseBackupEvidenceRevision), f, transport, &enabled)

	disabled := submit("project", "disabled", `"1"`, http.StatusAccepted)
	if _, err := store.Approve(ctx, recoveryActor, scope, disabled.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved own backup: %v", err)
	}
	approve(disabled)
	if op := wait(disabled, "failed"); op.OutcomeReason != "database_backup_disabled" || f.writes.Load() != 0 {
		t.Fatal("disabled backup reached the provider")
	}
	enabled.Store(true)
	f.replica.Store(true)
	replica := submit("project", "replica", `"1"`, http.StatusAccepted)
	approve(replica)
	if op := wait(replica, "failed"); op.OutcomeReason != "database_backup_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatal("read-only replica reached the provider")
	}
	f.replica.Store(false)

	local := databaseBackupEvidenceAPI(t, app)
	var output bytes.Buffer
	if err := commands.RunOperationsClient(ctx, []string{"create-database-backup", "tenant", "project", "--idempotency-key", "first", "--if-match", "1"},
		local.URL, recoveryActor, bytes.NewReader(payload), &output, local.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var first operations.Operation
	if err := json.Unmarshal(output.Bytes(), &first); err != nil || first.Action != "create-database-backup" || first.ID == "" {
		t.Fatalf("invalid CLI receipt: %v", err)
	}
	if f.engine != "sqlserver" {
		// 模拟旧版本在滚动升级期间创建的华为云意图行。
		bucketSweepSQL(t, db, `UPDATE cmp_database_backup_intents SET scope_id=NULL WHERE operation_id=$1`, first.ID)
	}
	if pending, err := store.Get(ctx, recoveryActor, scope, first.ID); err != nil || pending.DatabaseBackupIntent == nil ||
		pending.DatabaseBackupIntent.Engine != f.engine || pending.DatabaseBackupIntent.Name != "" || pending.DatabaseBackupIntent.BackupID != "" {
		t.Fatalf("pending detail disclosed the provider correlation name or omitted the engine: %v", err)
	}
	if replay := submit("project", "first", `"1"`, http.StatusAccepted); replay.ID != first.ID {
		t.Fatal("same key allocated another backup")
	}
	submit("project", "in-progress", `"1"`, http.StatusConflict)
	transfer := inventory.OwnershipTransfer{Account: f.vendor, Region: f.region, Kind: provider.DatabaseInstance,
		AssetID: f.instance, TargetProject: "other"}
	if _, err := inventory.NewStore(db).TransferOwnership(ctx, recoveryActor, scope, 1, transfer); !errors.Is(err, identity.ErrAccountConflict) {
		t.Fatalf("backup did not reserve database ownership: %v", err)
	}
	approve(first)
	first = wait(first, "succeeded")
	checkHuaweiDatabaseBackupResult(t, first, f, true)
	checkDatabaseBackupEvidence(t, db, local, &f.vpcCreationFixture, transport, first, f.writes.Load)
	if f.writes.Load() != 1 || f.exact.Load() == 0 {
		t.Fatal("normal receipt did not use exactly one write and a scoped lookup")
	}

	f.loseReply.Store(true)
	if f.engine == "sqlserver" {
		f.partial.Store(true)
	} else {
		f.ambiguous.Store(true)
	}
	lost := submit("project", "lost-reply", `"1"`, http.StatusAccepted)
	approve(lost)
	if review := wait(lost, "needs_review"); review.ProviderRequestID != "" || review.OutcomeReason != "database_backup_requires_evidence" || f.writes.Load() != 2 {
		t.Fatalf("ambiguous or partial backup evidence was accepted: %+v", review)
	}
	if _, err := store.Resolve(ctx, recoveryReviewer, scope, lost.ID, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/manual-claim",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed readback: %v", err)
	}
	f.ambiguous.Store(false)
	f.partial.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, recoveryReviewer, lost.ID)
	lost = wait(lost, "succeeded")
	checkHuaweiDatabaseBackupResult(t, lost, f, false)
	checkDatabaseBackupEvidence(t, db, local, &f.vpcCreationFixture, transport, lost, f.writes.Load)
	if f.writes.Load() != 2 || f.byName.Load() < 2 {
		t.Fatal("lost receipt recovery did not remain read-only")
	}
	var successes int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox b JOIN cmp_instance_operation_events e ON (e.event_id=b.sequence)
		WHERE e.operation_id IN ($1,$2) AND b.event_type='database-instance.operation.succeeded'`, first.ID, lost.ID).Scan(&successes); err != nil || successes != 2 {
		t.Fatalf("expected one success notification per backup: count=%d err=%v", successes, err)
	}
}

func checkHuaweiDatabaseBackupResult(t *testing.T, op operations.Operation, f *huaweiDatabaseBackupFixture, receipt bool) {
	t.Helper()
	expected := f.last.Load()
	intent := op.DatabaseBackupIntent
	if expected == nil || intent == nil || op.OutcomeReason != "database_backup_observed" ||
		intent.Engine != f.engine || intent.Name != expected.Name || intent.BackupID != expected.ID ||
		(receipt && op.ProviderRequestID != expected.ID) || (!receipt && op.ProviderRequestID != "") {
		t.Fatalf("wrong observed backup: %+v", op)
	}
}

func startHuaweiDatabaseBackupWorker(t *testing.T, store operations.Store, f *huaweiDatabaseBackupFixture, transport http.RoundTripper, enabled *atomic.Bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := publiccloud.Connect(ctx, binding.Provider, publiccloud.Config{
				Regions: []string{f.region}, AccountID: f.account, ProjectID: fixtureHuaweiProject,
				IAMToken: fixtureHuaweiIAM, AllowDatabaseBackup: enabled.Load(),
			}, transport)
			if err != nil {
				return nil, err
			}
			if client.Identity() != binding.RemoteIdentity {
				return nil, identity.ErrForbidden
			}
			return client, nil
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
			t.Error("database backup worker did not stop")
		}
	})
}
