package cloudtest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceTencentDatabaseManualBackup(t *testing.T) {
	runTencentDatabaseManualBackupCases(t, false)
}

func runTencentDatabaseManualBackupCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	for _, target := range []struct{ name, product, engine, service, version, instance, method, device string }{
		{"mysql-logical", provider.TencentCDB, "mysql", "cdb", "2017-03-20", "cdb-fixture", "Logical", "UNIVERSAL"},
		{"mysql-snapshot", provider.TencentCDB, "mysql", "cdb", "2017-03-20", "cdb-fixture", "Snapshot", "CLOUD_NATIVE_CLUSTER"},
		{"postgresql", provider.TencentPostgreSQL, "postgresql", "postgres", "2017-03-12", "postgres-fixture", "Physical", ""},
		{"sqlserver", provider.TencentSQLServer, "sqlserver", "sqlserver", "2018-03-28", "mssql-fixture", "Instance", ""},
	} {
		t.Run(target.name, func(t *testing.T) {
			t.Parallel()
			testTencentDatabaseBackup(t, &tencentDatabaseBackupFixture{product: target.product, engine: target.engine,
				instance: target.instance, service: target.service, version: target.version, method: target.method, device: target.device}, checkSendGuard)
		})
	}
}

func testTencentDatabaseBackup(t *testing.T, fixture *tencentDatabaseBackupFixture, checkSendGuard bool) {
	t.Helper()
	const region = "ap-guangzhou"
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	binding := vpcCreationFixture{vendor: provider.TencentCVM, account: "1000000000000002", region: region}
	seedSnapshotDeletion(t, db, &snapshotDeletionFixture{vendor: binding.vendor, region: region,
		volume: "fixture-volume", id: "fixture-snapshot", class: "standard"}, binding.remoteIdentity(), recoveryActor, recoveryReviewer)
	bucketSweepSQL(t, db, `WITH target AS (
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant',$1,$2,'database-instance',1,now()) RETURNING scope_id
	)
	INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,database_instance)
	SELECT scope_id,$3,'fixture-primary','Running',1,jsonb_build_object('product',$4::text,'engine',$5::text) FROM target`,
		binding.vendor, region, fixture.instance, fixture.product, fixture.engine)

	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	if checkSendGuard {
		verifyDatabaseBackupWriteBlocked(t, db, &binding, fixture.instance, cloudFixtureTransport{endpoint, remote.Client().Transport}, fixture.writes.Load)
		return
	}
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	payload := recoveryTestJSON(t, operations.DatabaseBackupInput{Account: binding.vendor, Region: region, AssetID: fixture.instance})
	submit := func(project, key, revision string, status int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/tenants/tenant/projects/"+project+"/databases/backups", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+recoveryActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", revision)
		response := httptest.NewRecorder()
		api.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("submit %s: status=%d, want=%d, body=%s", key, response.Code, status, response.Body)
		}
		var op operations.Operation
		if status == http.StatusAccepted {
			testsupport.DecodeProjectData(t, response, &op)
			if op.Status != "awaiting_approval" || op.AssetID != fixture.instance || op.Action != "create-database-backup" {
				t.Fatalf("unexpected backup operation: %+v", op)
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
	var topic string
	var attempts int
	if err := db.QueryRowContext(ctx, "SELECT topic,max_attempts FROM cmp_operation_tasks WHERE id=$1", cancel.ID).Scan(&topic, &attempts); err != nil ||
		topic != "cmp.database-backup.tencent.v1" || attempts < 481 {
		t.Fatalf("unexpected task topic or observation budget: %q, %d, %v", topic, attempts, err)
	}
	for _, oldTopic := range []string{"cmp.instance.v1", "cmp.database-backup.huawei.v1", "cmp.database-backup.alibaba.v1"} {
		if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic=$1 WHERE id=$2", oldTopic, cancel.ID); err == nil {
			t.Fatalf("old topic %s could claim a Tencent backup", oldTopic)
		}
	}
	if result, err := store.CancelBeforeDispatch(ctx, recoveryActor, scope, cancel.ID); err != nil || result.OutcomeReason != "canceled_before_dispatch" {
		t.Fatalf("queued backup could not be canceled: %v", err)
	}
	var enabled atomic.Bool
	enabled.Store(true)
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	startTencentDatabaseBackupWorker(t, store.WithDispatchRevision(databaseBackupEvidenceRevision), &binding, transport, &enabled)
	fixture.mode.Store(tencentBackupReplica)
	replica := submit("project", "replica", `"1"`, http.StatusAccepted)
	if _, err := store.Approve(ctx, recoveryActor, scope, replica.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved own backup: %v", err)
	}
	approve(replica)
	if refused := wait(replica, "failed"); refused.OutcomeReason != "database_backup_preconditions_unconfirmed" || fixture.writes.Load() != 0 {
		t.Fatal("replica reached the backup API")
	}

	fixture.mode.Store(tencentBackupWrongEvidence)
	backup := submit("project", "backup", `"1"`, http.StatusAccepted)
	if duplicate := submit("project", "backup", `"1"`, http.StatusAccepted); duplicate.ID != backup.ID {
		t.Fatal("idempotency key allocated another operation")
	}
	submit("project", "conflicting-backup", `"1"`, http.StatusConflict)
	approve(backup)
	review := wait(backup, "needs_review")
	if review.ProviderRequestID != tencentBackupRequest || review.DatabaseBackupIntent == nil ||
		review.DatabaseBackupIntent.BackupID != "" || review.OutcomeReason != "database_backup_requires_evidence" || fixture.writes.Load() != 1 {
		t.Fatalf("incorrect source was accepted or receipt was lost: %+v", review)
	}
	enabled.Store(false)
	fixture.mode.Store(tencentBackupReady)
	fixture.pendingOnce.Store(true)
	retryFixtureObservation(t, store, scope, recoveryReviewer, backup.ID, "fixture/tencent-native-receipt")
	result := wait(backup, "succeeded")
	assertTencentDatabaseBackup(t, result, fixture)
	local := databaseBackupEvidenceAPI(t, api)
	checkDatabaseBackupEvidence(t, db, local, &binding, transport, result, fixture.writes.Load)
	var firstLease bool
	var events int
	if err := db.QueryRowContext(ctx, `SELECT first_lease_at IS NOT NULL,
		(SELECT count(*) FROM cmp_operation_event_outbox b JOIN cmp_instance_operation_events e ON e.event_id=b.sequence
		 WHERE e.operation_id=$1 AND b.event_type='database-instance.operation.succeeded')
		FROM cmp_operation_tasks WHERE id=$1`, backup.ID).Scan(&firstLease, &events); err != nil || !firstLease || events != 1 {
		t.Fatalf("unexpected task lease or outbox state: %t, %d, %v", firstLease, events, err)
	}

	enabled.Store(true)
	fixture.mode.Store(tencentBackupLostReceipt)
	reads := fixture.reads.Load()
	lost := submit("project", "lost", `"1"`, http.StatusAccepted)
	approve(lost)
	review = wait(lost, "needs_review")
	if review.OutcomeReason != "database_backup_receipt_missing" || review.ProviderRequestID != "" || fixture.writes.Load() != 2 || fixture.reads.Load() != reads {
		t.Fatalf("lost response was guessed or resent: %+v", review)
	}
	if _, err := store.RetryCreationObservation(ctx, recoveryReviewer, scope, lost.ID,
		operations.ObservationRetry{EvidenceRef: "fixture/tencent-console"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("unexpected observation after receipt loss: %v", err)
	}
}

func assertTencentDatabaseBackup(t *testing.T, operation operations.Operation, fixture *tencentDatabaseBackupFixture) {
	t.Helper()
	intent := operation.DatabaseBackupIntent
	if intent == nil || intent.Engine != fixture.engine || intent.BackupMethod != fixture.method ||
		operation.OutcomeReason != "database_backup_observed" || operation.ProviderRequestID != tencentBackupRequest ||
		fixture.writes.Load() != 1 || fixture.pendingOnce.Load() {
		t.Fatalf("unexpected settled backup: %+v", operation)
	}
	if fixture.engine == "postgresql" {
		if intent.BackupID != tencentBackupPostgresID || intent.ProviderBackupID != tencentBackupPostgresID || intent.Name != "" || intent.ProviderJobID != "" {
			t.Fatalf("wrong PostgreSQL backup evidence: %+v", intent)
		}
	} else if intent.BackupID != tencentBackupNumericID || intent.ProviderJobID != tencentBackupTaskID || intent.ProviderBackupID != "" ||
		!strings.HasPrefix(intent.Name, "cmp-rds-") {
		t.Fatalf("wrong backup identity or receipt: %+v", intent)
	}
}

func startTencentDatabaseBackupWorker(t *testing.T, store operations.Store, fixture *vpcCreationFixture, transport http.RoundTripper, enabled *atomic.Bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- store.RunWorker(ctx, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			client, err := publiccloud.Connect(ctx, binding.Provider, publiccloud.Config{Regions: []string{fixture.region},
				AccountID: fixture.account, AccessKeyID: fixtureLaunchKey, AccessKeySecret: fixtureLaunchSecret, SecurityToken: fixtureLaunchSession,
				AllowDatabaseBackup: enabled.Load()}, transport)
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
			t.Error("Tencent database backup worker did not stop")
		}
	})
}
