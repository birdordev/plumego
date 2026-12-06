package cloudtest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func TestAcceptanceTencentPostgresRecovery(t *testing.T) {
	runTencentPostgresRecoveryCases(t, false)
}

func runTencentPostgresRecoveryCases(t *testing.T, checkSendGuard bool) {
	t.Helper()
	t.Run("point-in-time", func(t *testing.T) { checkTencentPostgresRecovery(t, false, checkSendGuard) })
	t.Run("backup", func(t *testing.T) { checkTencentPostgresRecovery(t, true, checkSendGuard) })
}

func checkTencentPostgresRecovery(t *testing.T, fromBackup, checkSendGuard bool) {
	t.Helper()
	if checkSendGuard {
		t.Parallel()
	}
	ctx, db := t.Context(), dbtest.Open(t)
	point := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	f := &tencentPostgresRecoveryFixture{
		databaseFixture: &databaseFixture{
			vpcCreationFixture: vpcCreationFixture{vendor: provider.TencentCVM, account: "100000000001", region: "ap-guangzhou"},
			id:                 postgresCloneSource, product: provider.TencentPostgreSQL,
		},
		point: point,
		spec: provider.DatabaseRecovery{Engine: "postgresql", SourceID: postgresCloneSource, Name: recoveryName, RestoreTime: point,
			DatabaseRecoveryPlacement: provider.DatabaseRecoveryPlacement{VPC: "vpc-isolatedrds", Subnet: "subnet-isolatedrds",
				SecurityGroup: "sg-isolatedrds", Zone: "ap-guangzhou-3", Flavor: "pg.it.xlarge8", StorageType: "CLOUD_SSD",
				StorageGiB: 40, CPU: 4, MemoryMiB: 8192}},
	}
	if fromBackup {
		f.spec.BackupID, f.spec.RestoreTime = postgresCloneBackup, time.Time{}
	}
	seedTencentDatabaseRecovery(t, db, f.databaseFixture, f.spec.DatabaseRecoveryPlacement, f.spec.Engine, "16.8")
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	cfg := publiccloud.Config{Regions: []string{f.region}, AccountID: f.account, AccessKeyID: fixtureLaunchKey,
		AccessKeySecret: fixtureLaunchSecret, SecurityToken: fixtureLaunchSession,
		TencentPostgresRecoveryPlacements: map[string]provider.DatabaseRecoveryPlacement{f.region: f.spec.DatabaseRecoveryPlacement}}
	connect := func(ctx context.Context) (*publiccloud.Client, error) {
		return publiccloud.Connect(ctx, f.vendor, cfg, transport)
	}
	client, err := connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assets := inventory.NewStore(db)
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.DatabaseInstance}
	input := operations.DatabaseRecoveryInput{Account: f.vendor, Region: f.region, DatabaseRecovery: f.spec}
	if fromBackup {
		selectDatabaseRecoveryBackup(t, assets, key, client, &input, f.spec.BackupID)
	} else {
		if err := assets.RefreshDatabaseRestoreWindows(ctx, key, f.id, 1, client); err != nil {
			t.Fatal(err)
		}
		window, err := assets.ReadDatabaseRestoreWindows(ctx, recoveryActor, inventory.DatabaseAssetQuery{Tenant: "tenant",
			Project: "project", Account: f.vendor, Region: f.region, ID: f.id})
		if err != nil {
			t.Fatal(err)
		}
		input.ObservedAt = window.ObservedAt
	}
	if checkSendGuard {
		verifyDatabaseRecoveryWriteBlocked(t, db, input, cloudDispatchFixtureConnector(cfg, transport), f.writes.Load,
			func(id string) { f.operation.Store(&id) }, fromBackup)
		return
	}

	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	loseConfirmationReply, assertRecovered := startDatabaseRecoveryWorker(t, db, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
		client, err := connect(ctx)
		if err != nil {
			return nil, err
		}
		if binding.Provider != f.vendor || binding.RemoteIdentity != client.Identity() {
			return nil, identity.ErrForbidden
		}
		return client.InstanceOperator(), nil
	})
	submit := func(key string, request operations.DatabaseRecoveryInput, status int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, recoveryRoute, bytes.NewReader(recoveryTestJSON(t, request)))
		req.Header.Set("Authorization", "Bearer "+recoveryActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("PostgreSQL recovery %s: %d, want %d: %s", key, w.Code, status, w.Body)
		}
		var op operations.Operation
		if status == http.StatusAccepted {
			testsupport.DecodeProjectData(t, w, &op)
			if op.AssetID != f.id || op.Status != "awaiting_approval" || op.ID == "" {
				t.Fatalf("unexpected PostgreSQL recovery operation %+v", op)
			}
			f.operation.Store(&op.ID)
		}
		return op
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, recoveryReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, recoveryActor, op.ID, state, true)
	}

	unsupported := input
	unsupported.Engine = ""
	submit("wrong-engine", unsupported, http.StatusBadRequest)
	for _, invalid := range []struct {
		mode int32
		key  string
	}{{postgresCloneEncrypted, "encrypted-source"}, {postgresCloneUnavailable, "expired-backup-or-outside-window"},
		{postgresCloneInsufficientStorage, "minimum-capacity"}} {
		f.mode.Store(invalid.mode)
		op := submit(invalid.key, input, http.StatusAccepted)
		approve(op)
		wait(op, "failed")
	}
	if f.writes.Load() != 0 {
		t.Fatal("invalid source, restore point or target size reached clone dispatch")
	}

	f.mode.Store(postgresCloneWrongOrder)
	op := submit("clone", input, http.StatusAccepted)
	if again := submit("clone", input, http.StatusAccepted); again.ID != op.ID {
		t.Fatal("idempotent request returned a different clone operation")
	}
	if _, err := store.Approve(ctx, recoveryActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester approved their own clone: %v", err)
	}
	approve(op)
	assertRecoveryQueue(t, db, op.ID, "cmp.database-recovery.tencent-postgresql.v1", 1921)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic='cmp.database-recovery.huawei.v1' WHERE id=$1", op.ID); err == nil {
		t.Fatal("a Huawei worker could claim a Tencent PostgreSQL clone")
	}
	op = wait(op, "needs_review")
	if op.ProviderRequestID != postgresCloneOrder || op.DatabaseRecoveryIntent == nil ||
		op.DatabaseRecoveryIntent.TargetID != postgresCloneTarget || !op.DatabaseRecoveryIntent.CanRetryObservation {
		t.Fatalf("clone receipt not persisted for independent review: %+v", op)
	}
	f.mode.Store(postgresCloneWrongTarget)
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "native/wrong-network")
	wait(op, "needs_review")
	var visible bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM cmp_inventory_objects WHERE external_id=$1)",
		postgresCloneTarget).Scan(&visible); err != nil || visible {
		t.Fatalf("unverified target entered inventory: %t %v", visible, err)
	}
	f.mode.Store(postgresCloneNormal)
	loseConfirmationReply()
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "native/approved-topology")
	op = wait(op, "succeeded")
	assertRecovered(op)
	assertTencentRecoveryRegistered(t, db, op, postgresCloneTarget)
	detail := scheduleResponse(t, app, http.MethodGet, "/v1/tenants/tenant/projects/project/operations/"+op.ID, recoveryActor, "", "", http.StatusOK)
	for _, private := range []string{*f.marker.Load(), fixtureDatabaseHost, backupFixtureURL, "fixture-private-pg-key"} {
		if strings.Contains(detail.Body.String(), private) {
			t.Fatal("operation detail disclosed native endpoints or private evidence")
		}
	}
	if f.writes.Load() != 1 {
		t.Fatal("read-only observation repeated the clone request")
	}
	if fromBackup {
		checkDatabaseRecoveryEvidence(t, db, cfg, transport, op, f.writes.Load)
	}

	f.mode.Store(postgresCloneLostReceipt)
	lost := submit("lost-receipt", input, http.StatusAccepted)
	approve(lost)
	lost = wait(lost, "needs_review")
	if lost.OutcomeReason != "database_recovery_receipt_unavailable" || lost.DatabaseRecoveryIntent == nil ||
		lost.DatabaseRecoveryIntent.CanRetryObservation || lost.ProviderRequestID != "" || f.writes.Load() != 2 {
		t.Fatalf("lost receipt was replayed or retained as usable: %+v", lost)
	}
	if _, err := store.RetryCreationObservation(ctx, recoveryReviewer, scope, lost.ID,
		operations.ObservationRetry{EvidenceRef: "native/absent-order"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("read-only observation accepted a clone with no receipt: %v", err)
	}
}
