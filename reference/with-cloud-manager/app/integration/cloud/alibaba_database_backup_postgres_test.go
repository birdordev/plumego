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
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceAlibabaDatabaseManualBackup(t *testing.T) {
	runAlibabaDatabaseManualBackupCases(t, false)
}

func runAlibabaDatabaseManualBackupCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	for _, source := range []struct{ name, engine, instance, storage, method string }{
		{"mysql", "mysql", "rm-fixtureprimary", "cloud_essd", "Snapshot"},
		{"postgresql", "postgresql", "pgm-fixtureprimary", "local_ssd", "Physical"},
		{"sqlserver-physical", "sqlserver", "rm-fixturesql", "local_ssd", "Physical"},
		{"sqlserver-snapshot", "sqlserver", "rm-fixturesql", "cloud_essd", "Snapshot"},
		{"mariadb", "mariadb", "rm-fixturemaria", "cloud_essd", "Snapshot"},
	} {
		t.Run(source.name, func(t *testing.T) {
			t.Parallel()
			f := &alibabaDatabaseBackupFixture{vpcCreationFixture: vpcCreationFixture{
				vendor: provider.AlibabaECS, account: "1000000000000002", region: "cn-hangzhou",
			}, engine: source.engine, instance: source.instance, storage: source.storage, method: source.method}
			checkAlibabaDatabaseManualBackup(t, f, checkSendGuard)
		})
	}
}

func checkAlibabaDatabaseManualBackup(t *testing.T, f *alibabaDatabaseBackupFixture, checkSendGuard bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: f.vendor, region: f.region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, f.remoteIdentity(), recoveryActor, recoveryReviewer)
	bucketSweepSQL(t, db, `WITH target AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'database-instance',1,now()) RETURNING scope_id
	)
	INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,database_instance)
	SELECT scope_id,$3,'fixture-primary','Running',1,jsonb_build_object('product','alibaba-rds','engine',$4::text) FROM target`,
		f.vendor, f.region, f.instance, f.engine)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	if checkSendGuard {
		verifyDatabaseBackupWriteBlocked(t, db, &f.vpcCreationFixture, f.instance, cloudFixtureTransport{endpoint, remote.Client().Transport}, f.writes.Load)
		return
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	payload := recoveryTestJSON(t, operations.DatabaseBackupInput{Account: f.vendor, Region: f.region, AssetID: f.instance})
	submit := func(project, key, revision string, status int) operations.Operation {
		t.Helper()
		const projects = "/v1/tenants/tenant/projects/"
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, projects+project+"/databases/backups", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+recoveryActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", revision)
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
	cancel := submit("project", "cancel", `"1"`, http.StatusAccepted)
	approve(cancel)
	expectedTopic, expectedAttempts := "cmp.database-backup.alibaba.v1", 121
	legacyTopics := []string{"cmp.instance.v1", "cmp.database-backup.huawei.v1"}
	if f.engine == "sqlserver" || f.engine == "mariadb" {
		expectedTopic, expectedAttempts = "cmp.database-backup.rds.v2", 601
		legacyTopics = append(legacyTopics, "cmp.database-backup.alibaba.v1")
	}
	var topic string
	var attempts int
	if err := db.QueryRowContext(ctx, "SELECT topic,max_attempts FROM cmp_operation_tasks WHERE id=$1", cancel.ID).Scan(&topic, &attempts); err != nil ||
		topic != expectedTopic || attempts != expectedAttempts {
		t.Fatalf("wrong backup topic or attempt budget: %s (%d, %v)", topic, attempts, err)
	}
	for _, old := range legacyTopics {
		if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic=$1 WHERE id=$2", old, cancel.ID); err == nil {
			t.Fatalf("old queue accepted the Alibaba backup: %s", old)
		}
	}
	if canceled, err := store.CancelBeforeDispatch(ctx, recoveryActor, scope, cancel.ID); err != nil || canceled.OutcomeReason != "canceled_before_dispatch" {
		t.Fatalf("queued backup was not canceled: %v", err)
	}
	var enabled atomic.Bool
	enabled.Store(true)
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	startAlibabaDatabaseBackupWorker(t, store.WithDispatchRevision(databaseBackupEvidenceRevision), f, transport, &enabled)
	f.mode.Store(alibabaBackupReplica)
	replica := submit("project", "replica", `"1"`, http.StatusAccepted)
	if _, err := store.Approve(ctx, recoveryActor, scope, replica.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved own backup: %v", err)
	}
	approve(replica)
	if refused := wait(replica, "failed"); refused.OutcomeReason != "database_backup_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatal("read-only instance reached the provider")
	}
	f.mode.Store(alibabaBackupWrongJob)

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
	if replay := submit("project", "first", `"1"`, http.StatusAccepted); replay.ID != first.ID {
		t.Fatal("same key allocated another backup")
	}
	submit("project", "overlapping", `"1"`, http.StatusConflict)
	approve(first)
	if review := wait(first, "needs_review"); review.DatabaseBackupIntent == nil || review.DatabaseBackupIntent.BackupID != "" ||
		review.ProviderRequestID != alibabaDatabaseBackupRequest || review.OutcomeReason != "database_backup_requires_evidence" || f.setReads.Load() != 0 {
		t.Fatalf("wrong native job was accepted: %+v", review)
	}
	enabled.Store(false)
	f.mode.Store(alibabaBackupWrongSet)
	retryFixtureObservation(t, store, scope, recoveryReviewer, first.ID, "fixture/verified-job")
	if review := wait(first, "needs_review"); review.DatabaseBackupIntent == nil || review.DatabaseBackupIntent.BackupID != "" ||
		review.OutcomeReason != "database_backup_requires_evidence" || f.setReads.Load() != 1 {
		t.Fatalf("wrong native backup set was accepted: %+v", review)
	}
	f.mode.Store(alibabaBackupObserved)
	f.pendingOnce.Store(true)
	retryFixtureObservation(t, store, scope, recoveryReviewer, first.ID, "fixture/verified-backup-set")
	confirmed := wait(first, "succeeded")
	intent := confirmed.DatabaseBackupIntent
	if intent == nil || intent.Engine != f.engine || intent.Name != "" || intent.BackupID != f.backupID() ||
		intent.BackupMethod != f.method || intent.ProviderJobID != f.jobID() || confirmed.ProviderRequestID != alibabaDatabaseBackupRequest ||
		f.writes.Load() != 1 || f.pendingOnce.Load() || confirmed.OutcomeReason != "database_backup_observed" {
		t.Fatalf("backup was settled from the wrong evidence: %+v", confirmed)
	}

	checkDatabaseBackupEvidence(t, db, local, &f.vpcCreationFixture, transport, confirmed, f.writes.Load)

	enabled.Store(true)
	f.mode.Store(alibabaBackupLostReply)
	jobReads, setReads := f.jobReads.Load(), f.setReads.Load()
	lost := submit("project", "lost-reply", `"1"`, http.StatusAccepted)
	approve(lost)
	review := wait(lost, "needs_review")
	if review.DatabaseBackupIntent == nil || review.DatabaseBackupIntent.ProviderJobID != "" || review.ProviderRequestID != "" ||
		review.OutcomeReason != "database_backup_receipt_missing" || f.writes.Load() != 2 ||
		f.jobReads.Load() != jobReads || f.setReads.Load() != setReads {
		t.Fatalf("lost receipt caused a retry or guessed readback: %+v", review)
	}
	if _, err := store.RetryCreationObservation(ctx, recoveryReviewer, scope, lost.ID, operations.ObservationRetry{EvidenceRef: "fixture/native-audit"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("uncorrelated review queued a provider observation: %v", err)
	}
	if _, err := store.Resolve(ctx, recoveryReviewer, scope, lost.ID, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/manual-claim",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed the evidence: %v", err)
	}
	var successes int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox b JOIN cmp_instance_operation_events e ON e.event_id=b.sequence
		WHERE e.operation_id=$1 AND b.event_type='database-instance.operation.succeeded'`, first.ID).Scan(&successes); err != nil || successes != 1 {
		t.Fatalf("expected one success notification: count=%d err=%v", successes, err)
	}
}

func startAlibabaDatabaseBackupWorker(t *testing.T, store operations.Store, f *alibabaDatabaseBackupFixture, transport http.RoundTripper, enabled *atomic.Bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := publiccloud.Connect(ctx, binding.Provider, publiccloud.Config{
				Regions: []string{f.region}, AccountID: f.account, AccessKeyID: fixtureLaunchKey, AccessKeySecret: fixtureLaunchSecret,
				SecurityToken: fixtureLaunchSession, AllowDatabaseBackup: enabled.Load(),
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
