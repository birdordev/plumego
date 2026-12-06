package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/models"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

const (
	databaseRenameActor    = "fixture-database-rename-operator"
	databaseRenameReviewer = "fixture-database-rename-reviewer"
	databaseRenameBase     = "/v1/tenants/tenant/projects/"
)

func managedRenameConfirmationFault(t *testing.T, db *sql.DB, transport http.RoundTripper, writes *atomic.Int32) (operations.Store, http.RoundTripper, func(string)) {
	t.Helper()
	pitrExec(t, db, `CREATE SEQUENCE fixture_managed_rename_confirmation_conflict;
		CREATE FUNCTION fixture_managed_rename_confirmation_retry() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.outcome_reason IN ('database_name_observed','cache_name_observed')
				AND NOT (SELECT is_called FROM fixture_managed_rename_confirmation_conflict) THEN
				PERFORM nextval('fixture_managed_rename_confirmation_conflict');
				RAISE EXCEPTION 'fixture managed rename serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_managed_rename_confirmation_retry BEFORE UPDATE OF outcome_reason ON cmp_instance_operations
			FOR EACH ROW EXECUTE FUNCTION fixture_managed_rename_confirmation_retry();`)
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	arm := sync.OnceFunc(func() { fault.armed.Store(true) })
	workerTransport := pitrPowerTransport(func(r *http.Request) (*http.Response, error) {
		// 派发请求结束后的首次厂商读取属于只读结案尝试。
		observing := writes.Load() == 1
		res, err := transport.RoundTrip(r)
		if err == nil && observing {
			arm()
		}
		return res, err
	})
	return operations.NewStore(workerDB), workerTransport, func(id string) {
		t.Helper()
		waitPITRDone(t, db, id)
		var attempts, events int
		var conflict bool
		err := db.QueryRowContext(t.Context(), `SELECT attempts,
			(SELECT count(*) FROM cmp_operation_event_outbox AS box JOIN cmp_instance_operation_events AS ev ON ev.event_id=box.sequence
			 WHERE ev.operation_id=$1 AND ev.status='succeeded'),
			(SELECT is_called FROM fixture_managed_rename_confirmation_conflict)
			FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&attempts, &events, &conflict)
		if err != nil || !conflict || !fault.replyLost.Load() || writes.Load() != 1 || attempts != 2 || events != 1 {
			t.Fatalf("managed rename recovery: conflict=%t lost_reply=%t writes=%d attempts=%d events=%d err=%v",
				conflict, fault.replyLost.Load(), writes.Load(), attempts, events, err)
		}
	}
}

func TestAcceptancePublicCloudDatabaseRename(t *testing.T) {
	for _, f := range databaseRenameFixtures() {
		t.Run(f.id, func(t *testing.T) {
			t.Parallel()
			testPublicCloudDatabaseRename(t, f)
		})
	}
}

func databaseRenameFixtures() []*databaseRenameFixture {
	var fixtures []*databaseRenameFixture
	for _, target := range []struct{ vendor, account, region, product, id string }{
		{provider.TencentCVM, "100000000001", "ap-guangzhou", provider.TencentCDB, "cdb-fixture"},
		{provider.TencentCVM, "100000000001", "ap-guangzhou", provider.TencentPostgreSQL, "postgres-db-fixture"},
		{provider.TencentCVM, "100000000001", "ap-guangzhou", provider.TencentSQLServer, "mssql-db-fixture"},
		{provider.TencentCVM, "100000000001", "ap-guangzhou", provider.TencentSQLServer, "mssqlro-db-fixture"},
		{provider.AlibabaECS, "1000000000000002", "cn-hangzhou", provider.AlibabaRDS, "rm-fixture"},
		{provider.HuaweiECS, "1234567890abcdef1234567890abcdef", "cn-north-4", provider.HuaweiRDS, "97000000000040008000000000000001in01"},
	} {
		fixtures = append(fixtures, &databaseRenameFixture{databaseFixture: databaseFixture{
			vpcCreationFixture: vpcCreationFixture{vendor: target.vendor, account: target.account, region: target.region},
			id:                 target.id, product: target.product,
		}})
	}
	return fixtures
}

func testPublicCloudDatabaseRename(t *testing.T, f *databaseRenameFixture) {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	seedDatabaseRename(t, db, f)
	f.name.Store("original_name")
	f.pointRow = f.readTarget
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.serveRename(t, w, r) }))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := cloudFixtureTransport{endpoint, remote.Client().Transport}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(models.BuildRevisionHeader, managedRenameRevision)
		app.ServeHTTP(w, r)
	}))
	t.Cleanup(local.Close)
	store, assets := operations.NewStore(db), inventory.NewStore(db)
	var enabled atomic.Bool
	workerStore, workerTransport, assertRecovered := managedRenameConfirmationFault(t, db, transport, &f.writes)
	startDatabaseRenameWorker(t, workerStore.WithDispatchRevision(managedRenameRevision), f, workerTransport, &enabled)
	scope := identity.Scope{Tenant: "tenant", Project: "project"}
	payload := func(current, desired string) []byte {
		t.Helper()
		content, err := json.Marshal(operations.DatabaseRenameInput{
			Account: f.vendor, Region: f.region, AssetID: f.id, CurrentName: &current, Name: desired,
		})
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	submit := func(project, key, revision string, body []byte, want int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, databaseRenameBase+project+"/databases/rename", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+databaseRenameActor)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("If-Match", revision)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("rename %s status=%d want=%d: %s", key, w.Code, want, w.Body)
		}
		var op operations.Operation
		if want == http.StatusAccepted {
			testsupport.DecodeProjectData(t, w, &op)
			if op.ResourceKind != provider.DatabaseInstance || op.Action != "rename-database-instance" ||
				w.Header().Get("Location") != databaseRenameBase+project+"/operations/"+op.ID {
				t.Fatalf("invalid receipt: %+v", op)
			}
		}
		return op
	}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, databaseRenameReviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(op operations.Operation, state string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, databaseRenameActor, op.ID, state, true)
	}

	body := payload("original_name", "Renamed_Database")
	submit("other", "wrong-project", `"1"`, body, http.StatusForbidden)
	submit("project", "wrong-revision", `"2"`, body, http.StatusPreconditionFailed)
	submit("project", "wrong-name", `"1"`, payload("expired", "Next_name"), http.StatusPreconditionFailed)
	submit("project", "invalid-name", `"1"`, payload("original_name", "1invalid"), http.StatusBadRequest)

	disabled := submit("project", "disabled", `"1"`, body, http.StatusAccepted)
	if disabled.Status != "awaiting_approval" {
		t.Fatal(disabled.Status)
	}
	if _, err := store.Approve(ctx, databaseRenameActor, scope, disabled.ID, operations.Approval{Decision: "approve"}); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("requester could approve: %v", err)
	}
	approve(disabled)
	if op := wait(disabled, "failed"); op.OutcomeReason != "database_rename_disabled" || f.writes.Load() != 0 {
		t.Fatalf("disabled action unexpectedly sent: %+v", op)
	}

	enabled.Store(true)
	drift := submit("project", "remote-drift", `"1"`, body, http.StatusAccepted)
	f.name.Store("externally_changed")
	approve(drift)
	if op := wait(drift, "failed"); op.OutcomeReason != "database_rename_preconditions_unconfirmed" || f.writes.Load() != 0 {
		t.Fatalf("drift did not stop dispatch: %+v", op)
	}
	f.name.Store("original_name")

	frozen := submit("project", "freeze-after-dispatch", `"1"`, body, http.StatusAccepted)
	invalidateFixtureDispatch(t, db, `UPDATE cmp_operation_recovery_fence
		SET generation=generation+1,frozen=true,cutoff_at=clock_timestamp() WHERE singleton;`)
	approve(frozen)
	assertFixtureDispatchBlocked(t, db, frozen.ID, 0, f.writes.Load)
	pitrExec(t, db, `DROP TRIGGER fixture_invalidate_dispatch ON cmp_instance_operations;
		UPDATE cmp_operation_recovery_fence SET frozen=false WHERE singleton;`)

	var output bytes.Buffer
	if err := commands.RunOperationsClient(ctx, []string{"rename-database-instance", "tenant", "project", "--idempotency-key", "first", "--if-match", "1"},
		local.URL, databaseRenameActor, bytes.NewReader(body), &output, local.Client().Transport); err != nil {
		t.Fatal(err)
	}
	var first operations.Operation
	if err := json.Unmarshal(output.Bytes(), &first); err != nil || first.Status != "awaiting_approval" || first.ID == "" {
		t.Fatalf("incorrect CLI receipt: %s %v", &output, err)
	}
	if replay := submit("project", "first", `"1"`, body, http.StatusAccepted); replay.ID != first.ID {
		t.Fatalf("replay changed operation ID: %+v", replay)
	}
	submit("project", "first", `"1"`, payload("original_name", "Other_name"), http.StatusConflict)
	submit("project", "parallel", `"1"`, body, http.StatusConflict)
	transfer := inventory.OwnershipTransfer{Account: f.vendor, Region: f.region, Kind: provider.DatabaseInstance, AssetID: f.id, TargetProject: "other"}
	if _, err := assets.TransferOwnership(ctx, databaseRenameActor, scope, 1, transfer); !errors.Is(err, identity.ErrAccountConflict) {
		t.Fatalf("active operation did not reserve ownership: %v", err)
	}
	claimed, err := assets.Claim(ctx, inventory.Key{Tenant: "tenant", Account: f.vendor, Region: f.region, Kind: provider.DatabaseInstance}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	approve(first)
	first = wait(first, "succeeded")
	assertRecovered(first.ID)
	if first.OutcomeReason != "database_name_observed" || first.ProviderRequestID != fixtureDatabaseReceipt || first.DatabaseRenameIntent == nil ||
		first.DatabaseRenameIntent.Product != f.product || first.DatabaseRenameIntent.CurrentName != "original_name" ||
		first.DatabaseRenameIntent.Name != "Renamed_Database" || first.DatabaseRenameIntent.OwnershipRevision != 1 {
		t.Fatalf("wrong intent or receipt: %+v", first)
	}
	if _, _, err := assets.ScanPage(ctx, claimed, staleAssetDiscovery{item: provider.Object{ID: f.id, Name: "original_name"}}); !errors.Is(err, inventory.ErrStale) {
		t.Fatalf("older inventory scan could publish: %v", err)
	}
	evidence := managedRenameEvidenceFixture{
		vendor: f.vendor, account: f.account, region: f.region, id: f.id,
		token: databaseRenameActor, reviewer: databaseRenameReviewer, receipt: fixtureDatabaseReceipt,
		writes: &f.writes, wrongTarget: &f.wrongTarget,
	}
	checkManagedRenameEvidence(t, db, local, evidence, transport, first, "")

	f.dropReply.Store(true)
	f.mismatchAfterWrite.Store(true)
	if f.product == provider.HuaweiRDS {
		publishDatabaseRenameTicketPolicy(t, db, store, scope)
	}
	second := submit("project", "lost-reply", `"1"`, payload("Renamed_Database", "Recovered_name"), http.StatusAccepted)
	if f.product == provider.HuaweiRDS {
		confirmDatabaseRenameTicket(t, store, scope, second)
	}
	approve(second)
	second = wait(second, "needs_review")
	if second.ProviderRequestID != "" || f.writes.Load() != 2 {
		t.Fatalf("lost receipt caused another dispatch: %+v, writes=%d", second, f.writes.Load())
	}
	if _, err := store.Resolve(ctx, databaseRenameReviewer, scope, second.ID, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/verified-instance",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed vendor observation: %v", err)
	}
	if _, err := assets.TransferOwnership(ctx, databaseRenameActor, scope, 1, transfer); !errors.Is(err, identity.ErrAccountConflict) {
		t.Fatalf("unresolved operation did not retain reservation: %v", err)
	}
	f.wrongTarget.Store(false)
	enabled.Store(false)
	retryNameChangeObservation(t, store, scope, databaseRenameReviewer, second.ID)
	second = wait(second, "succeeded")
	if f.writes.Load() != 2 {
		t.Fatalf("observation recovery repeated the mutation: %d", f.writes.Load())
	}
	assertDatabaseRenamePublished(t, db, f, second.ID)
	checkManagedRenameEvidence(t, db, local, evidence, transport, second, first.ID)
	list, err := store.List(ctx, databaseRenameActor, scope, operations.Query{Kind: provider.DatabaseInstance, Limit: 10})
	if err != nil || len(list.Items) != 5 {
		t.Fatalf("database filter did not return the five submissions: %+v, err=%v", list, err)
	}
}
