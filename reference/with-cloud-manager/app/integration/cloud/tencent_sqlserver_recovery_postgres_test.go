package cloudtest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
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

func TestAcceptanceTencentSQLServerRecovery(t *testing.T) {
	checkTencentSQLServerRecovery(t, false, false, false)
}

func TestAcceptanceTencentSQLServerPointRecovery(t *testing.T) {
	checkTencentSQLServerRecovery(t, true, false, false)
}

func TestAcceptanceTencentSQLServerSelectedRecovery(t *testing.T) {
	t.Run("backup", func(t *testing.T) { checkTencentSQLServerRecovery(t, false, true, false) })
	t.Run("point", func(t *testing.T) { checkTencentSQLServerRecovery(t, true, true, false) })
}

func TestAcceptanceTencentSQLServerFileRecovery(t *testing.T) {
	checkTencentSQLServerRecovery(t, false, true, true)
}

func checkTencentSQLServerRecovery(t *testing.T, fromPoint, selected, fromFile bool) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	f := &tencentSQLRecoveryFixture{databaseBackupsFixture: databaseBackupsFixture{
		databaseFixture: &databaseFixture{
			vpcCreationFixture: vpcCreationFixture{vendor: provider.TencentCVM, account: "100000000001", region: "ap-guangzhou"},
			id:                 sqlRecoverySource, product: provider.TencentSQLServer,
		},
		start: time.Now().UTC().Add(-time.Hour).Truncate(time.Second),
	}, selected: selected, file: fromFile}
	if fromPoint {
		f.point = f.start
	}
	placement := provider.DatabaseRecoveryPlacement{VPC: sqlRecoveryVPC, Subnet: sqlRecoverySubnet, SecurityGroup: sqlRecoveryGroup, Zone: sqlRecoveryZone}
	seedTencentDatabaseRecovery(t, db, f.databaseFixture, placement, "sqlserver", "2019")
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_objects
		(scope_id,external_id,name,status,seen_generation,links,database_instance)
		SELECT scope_id,$2,'target-db','Running',1,
			jsonb_build_array(jsonb_build_object('kind','network','relation','in_network','id',$3::text)),database_instance
		FROM cmp_inventory_objects WHERE external_id=$1`, f.id, sqlRecoveryTarget, sqlRecoveryVPC); err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serve(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := publiccloud.Config{AccountID: f.account, Regions: []string{f.region}, AccessKeyID: fixtureLaunchKey,
		AccessKeySecret: fixtureLaunchSecret, SecurityToken: fixtureLaunchSession,
		DatabaseBackupTimeZones: map[string]string{f.id: "UTC"},
		TencentSQLServerRecoveryTargets: map[string]publiccloud.TencentSQLServerRecoveryTarget{
			sqlRecoveryTarget: {Region: f.region, VPC: sqlRecoveryVPC, Subnet: sqlRecoverySubnet, SecurityGroup: sqlRecoveryGroup},
		},
	}
	if fromPoint {
		delete(cfg.DatabaseBackupTimeZones, f.id)
	}
	connect := func(ctx context.Context) (*publiccloud.Client, error) {
		return publiccloud.Connect(ctx, f.vendor, cfg, cloudFixtureTransport{endpoint, remote.Client().Transport})
	}
	client, err := connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	input := operations.DatabaseRecoveryInput{Account: f.vendor, Region: f.region, DatabaseRecovery: provider.DatabaseRecovery{
		Engine: "sqlserver", SourceID: f.id, DestinationID: sqlRecoveryTarget, DestinationRevision: 1,
	}}
	if fromFile {
		input.DatabaseNames = provider.DatabaseRecoveryNames{sqlRecoveryDB}
		input.BackupFileID = sqlRecoveryFileID
	} else if selected {
		input.DatabaseNames = provider.DatabaseRecoveryNames{sqlRecoveryOtherDB, sqlRecoveryDB}
	}
	assets := inventory.NewStore(db)
	key := inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.DatabaseInstance}
	if fromPoint {
		if err := assets.RefreshDatabaseRestoreWindows(ctx, key, f.id, 1, client); err != nil {
			t.Fatal(err)
		}
		snapshot, err := assets.ReadDatabaseRestoreWindows(ctx, recoveryActor, inventory.DatabaseAssetQuery{
			Tenant: "tenant", Project: "project", Account: f.vendor, Region: f.region, ID: f.id,
		})
		if err != nil || snapshot.Scope != provider.DatabaseRestoreSourceWindow {
			t.Fatalf("unexpected recovery window: %+v %v", snapshot, err)
		}
		input.RestoreTime, input.ObservedAt = f.point, snapshot.ObservedAt
	} else if fromFile {
		if err := assets.RefreshDatabaseBackups(ctx, key, f.id, 1, client); err != nil {
			t.Fatal(err)
		}
		page, err := assets.ReadDatabaseBackups(ctx, recoveryActor, inventory.BackupSnapshotQuery{
			Tenant: "tenant", Project: "project", Account: f.vendor, Region: f.region, ID: f.id, Limit: 10,
		})
		if err != nil || len(page.Backups) != 1 || !page.Backups[0].FileRecoveryEligible || page.Backups[0].RecoveryEligible ||
			page.Backups[0].ID != "group-"+sqlRecoveryGroupID {
			t.Fatalf("unavailable SQL Server backup group: %+v %v", page, err)
		}
		input.BackupID, input.ObservedAt = page.Backups[0].ID, page.ObservedAt
	} else {
		selectDatabaseRecoveryBackup(t, assets, key, client, &input, sqlServerPackagedBackupID)
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	store := operations.NewStore(db)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	submitJSON := func(key string, request []byte, status int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, recoveryRoute, bytes.NewReader(request))
		req.Header.Set("Authorization", "Bearer "+recoveryActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("SQL Server recovery %s: %d, want %d: %s", key, w.Code, status, w.Body)
		}
		var op operations.Operation
		if status == http.StatusAccepted {
			testsupport.DecodeProjectData(t, w, &op)
			if op.AssetID != f.id || op.Status != "awaiting_approval" || op.ID == "" {
				t.Fatalf("unexpected SQL Server recovery operation %+v", op)
			}
		}
		return op
	}
	submit := func(key string, request operations.DatabaseRecoveryInput, status int) operations.Operation {
		t.Helper()
		return submitJSON(key, recoveryTestJSON(t, request), status)
	}
	approve := func(op operations.Operation) {
		t.Helper()
		f.operation.Store(&op.ID)
		if _, err := store.Approve(ctx, recoveryReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, recoveryActor, op.ID, state, true)
	}
	assertReservations := func(operation string, want int) {
		t.Helper()
		var count int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_database_rename_reservations WHERE operation_id=$1 AND external_id IN ($2,$3)`,
			operation, f.id, sqlRecoveryTarget).Scan(&count)
		if err != nil || count != want {
			t.Fatalf("database reservations: %d, want %d: %v", count, want, err)
		}
	}

	stale := input
	if selected {
		selection := recoveryTestJSON(t, input.DatabaseNames)
		for _, value := range []string{`null`, `[]`, `["test","TEST"]`, `["test\u0000name"]`, `[null]`} {
			raw := recoveryTestJSON(t, input)
			raw = bytes.Replace(raw, selection, []byte(value), 1)
			submitJSON("invalid-selection", raw, http.StatusBadRequest)
		}
	}
	if fromFile {
		noFile := input
		noFile.BackupFileID = ""
		submit("group-without-file", noFile, http.StatusBadRequest)
		noGroup := input
		noGroup.BackupID = sqlServerPackagedBackupID
		submit("file-with-package", noGroup, http.StatusBadRequest)
		badGroup := input
		badGroup.BackupID = "group-unknown"
		submit("unobserved-group", badGroup, http.StatusPreconditionFailed)
		multiple := input
		multiple.DatabaseNames = provider.DatabaseRecoveryNames{sqlRecoveryOtherDB, sqlRecoveryDB}
		submit("file-with-multiple-databases", multiple, http.StatusBadRequest)
	}
	if fromPoint {
		oldSnapshot := input
		oldSnapshot.ObservedAt = oldSnapshot.ObservedAt.Add(-time.Second)
		submit("stale-window-snapshot", oldSnapshot, http.StatusPreconditionFailed)
		outside := input
		outside.RestoreTime = f.point.Add(-2 * time.Minute)
		submit("outside-snapshot-window", outside, http.StatusPreconditionFailed)
		subsecond := input
		subsecond.RestoreTime = f.point.Add(time.Millisecond)
		submit("subsecond", subsecond, http.StatusBadRequest)
		both := input
		both.BackupID = sqlServerPackagedBackupID
		submit("multiple-recovery-sources", both, http.StatusBadRequest)
	}
	stale.DestinationRevision = 2
	submit("stale-target", stale, http.StatusPreconditionFailed)
	same := input
	same.DestinationID = f.id
	submit("same-target", same, http.StatusBadRequest)
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
		SELECT 'tenant',scope_id,external_id,'other',2 FROM cmp_inventory_objects WHERE external_id=$1`, sqlRecoveryTarget); err != nil {
		t.Fatal(err)
	}
	submit("different-project", stale, http.StatusForbidden)
	if _, err := db.ExecContext(ctx, `DELETE FROM cmp_asset_ownership WHERE external_id=$1`, sqlRecoveryTarget); err != nil {
		t.Fatal(err)
	}
	canceled := submit("cancel", input, http.StatusAccepted)
	assertReservations(canceled.ID, 2)
	approve(canceled)
	queueTopic := "cmp.database-recovery.tencent-sqlserver.v1"
	if fromPoint {
		if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic=$2 WHERE id=$1", canceled.ID, queueTopic); err == nil {
			t.Fatal("a backup-only worker could claim the point recovery")
		}
		queueTopic = "cmp.database-recovery.tencent-sqlserver-point.v1"
	}
	if fromFile {
		if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic=$2 WHERE id=$1",
			canceled.ID, "cmp.database-recovery.tencent-sqlserver-selected.v1"); err == nil {
			t.Fatal("a packaged backup worker could claim the single-file recovery")
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_database_recovery_intents SET spec=spec-'backup_file_id' WHERE operation_id=$1`, canceled.ID); err == nil {
			t.Fatal("the approved file could be removed")
		}
		queueTopic = "cmp.database-recovery.tencent-sqlserver-file.v1"
	} else if selected {
		if _, err := db.ExecContext(ctx, "UPDATE cmp_operation_tasks SET topic=$2 WHERE id=$1", canceled.ID, queueTopic); err == nil {
			t.Fatal("a full-recovery worker could claim the selected recovery")
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_database_recovery_intents SET spec=spec-'database_names' WHERE operation_id=$1`, canceled.ID); err == nil {
			t.Fatal("removing the selected databases mutated the approved request")
		}
		queueTopic = "cmp.database-recovery.tencent-sqlserver-selected.v1"
	}
	assertRecoveryQueue(t, db, canceled.ID, queueTopic, 1921)
	if _, err := store.CancelBeforeDispatch(ctx, recoveryActor, scope, canceled.ID); err != nil {
		t.Fatal(err)
	}
	assertReservations(canceled.ID, 0)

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
	type preflightCheck struct {
		mode int32
		key  string
	}
	preflights := []preflightCheck{{sqlRecoveryOccupiedTarget, "occupied-target"}, {sqlRecoveryOpenGroup, "inbound-allowed"}}
	if fromPoint {
		preflights = append(preflights, preflightCheck{sqlRecoveryWindowDrift, "native-window-moved"})
		if !selected {
			preflights = append(preflights, preflightCheck{sqlRecoveryIncompleteDatabaseSet, "incomplete-database-set"})
		}
	} else if !fromFile {
		preflights = append(preflights, preflightCheck{sqlRecoveryPartialBackup, "partial-backup"})
	}
	if fromFile {
		preflights = append(preflights, preflightCheck{sqlRecoveryForeignFile, "foreign-file"},
			preflightCheck{sqlRecoveryFileWrongName, "wrong-file-database"}, preflightCheck{sqlRecoveryFileDuplicate, "ambiguous-file"})
	} else if selected {
		preflights = append(preflights, preflightCheck{sqlRecoverySelectionDrift, "selected-database-missing"})
	}
	for _, preflight := range preflights {
		f.mode.Store(preflight.mode)
		blocked := submit(preflight.key, input, http.StatusAccepted)
		approve(blocked)
		wait(blocked, "failed")
		assertReservations(blocked.ID, 0)
	}
	if f.writes.Load() != 0 {
		t.Fatal("failed preflight allowed a restore")
	}

	f.mode.Store(sqlRecoveryWrongFlow)
	if fromPoint {
		f.mode.Store(sqlRecoveryWrongRestoreTime)
	}
	op := submit("restore", input, http.StatusAccepted)
	reordered := input
	if selected && !fromFile {
		reordered.DatabaseNames = provider.DatabaseRecoveryNames{sqlRecoveryDB, sqlRecoveryOtherDB}
	}
	if replay := submit("restore", reordered, http.StatusAccepted); replay.ID != op.ID {
		t.Fatal("idempotent submission changed the operation")
	}
	if selected {
		changed := input
		if fromFile {
			changed.BackupFileID = "9007199254740996"
		} else {
			changed.DatabaseNames = provider.DatabaseRecoveryNames{sqlRecoveryDB}
		}
		submit("restore", changed, http.StatusConflict)
		view := wait(op, "awaiting_approval")
		if view.DatabaseRecoveryIntent == nil || !slices.Equal(view.DatabaseRecoveryIntent.DatabaseNames, reordered.DatabaseNames) ||
			view.DatabaseRecoveryIntent.BackupFileID != input.BackupFileID {
			t.Fatal("the approver could not review the exact selected set")
		}
	}
	submit("conflict", input, http.StatusConflict)
	_, err = store.SubmitDatabaseRename(ctx, recoveryActor, scope, "rename-destination", 1, operations.DatabaseRenameInput{
		Account: f.vendor, Region: f.region, AssetID: sqlRecoveryTarget, CurrentName: new("target-db"), Name: "renamed_target",
	})
	if err == nil {
		t.Fatal("another mutation could use the reserved destination")
	}
	if _, err := store.Approve(ctx, recoveryActor, scope, op.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester could approve recovery: %v", err)
	}
	approve(op)
	op = wait(op, "needs_review")
	if op.ProviderRequestID != strconv.Itoa(sqlRecoveryFlow) || op.DatabaseRecoveryIntent == nil ||
		op.DatabaseRecoveryIntent.TargetID != sqlRecoveryTarget || !op.DatabaseRecoveryIntent.CanRetryObservation || f.writes.Load() != 1 {
		t.Fatalf("native receipt was not retained: %+v", op)
	}
	assertReservations(op.ID, 2)
	f.mode.Store(sqlRecoveryWrongDatabase)
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "native/missing-expected-database")
	wait(op, "needs_review")
	f.mode.Store(sqlRecoveryNormal)
	if fromFile {
		f.mode.Store(sqlRecoveryForeignFile)
	} else if selected {
		f.mode.Store(sqlRecoverySelectionDrift)
	}
	loseConfirmationReply()
	retryFixtureObservation(t, store, scope, recoveryReviewer, op.ID, "native/confirmed-flow-and-databases")
	op = wait(op, "succeeded")
	assertRecovered(op)
	assertReservations(op.ID, 0)
	var reused, events int
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM cmp_inventory_objects WHERE external_id=$2),
		(SELECT count(*) FROM cmp_operation_event_outbox AS o JOIN cmp_instance_operation_events AS e ON e.event_id=o.sequence
		  WHERE e.operation_id=$1 AND o.event_type='database-instance.operation.succeeded')`, op.ID, sqlRecoveryTarget).Scan(&reused, &events)
	if err != nil || reused != 1 || events != 1 || f.writes.Load() != 1 {
		t.Fatalf("read-only confirmation registered duplicate assets or effects: %d %d %v", reused, events, err)
	}
	detail := scheduleResponse(t, app, http.MethodGet, "/v1/tenants/tenant/projects/project/operations/"+op.ID, recoveryActor, "", "", http.StatusOK)
	if strings.Contains(detail.Body.String(), sqlRecoveryDB) != selected ||
		strings.Contains(detail.Body.String(), sqlRecoveryUnselectedDB) ||
		strings.Contains(detail.Body.String(), backupFixtureURL) ||
		strings.Contains(detail.Body.String(), "fixture_private_path.bak") {
		t.Fatal("operation detail disclosed a database outside the submitted selection")
	}
	for _, name := range *f.created.Load() {
		if strings.Contains(detail.Body.String(), name) {
			t.Fatal("operation detail disclosed a native target database name")
		}
	}

	f.created.Store(nil)
	f.mode.Store(sqlRecoveryLostReceipt)
	lost := submit("lost-flow", input, http.StatusAccepted)
	approve(lost)
	lost = wait(lost, "needs_review")
	assertReservations(lost.ID, 2)
	if lost.OutcomeReason != "database_recovery_receipt_unavailable" || f.writes.Load() != 2 {
		t.Fatalf("missing receipt dispatched again or released reservations: %+v", lost)
	}
	if _, err := store.RetryCreationObservation(ctx, recoveryReviewer, scope, lost.ID, operations.ObservationRetry{EvidenceRef: "native/no-flow-id"}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("read-only retry accepted a missing flow receipt: %v", err)
	}
}
