package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
)

func TestAcceptanceRedfishPower(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	seedInventoryProviderProject(t, db)
	const reviewer = "fixture-redfish-independent-reviewer-token"
	const ref = "fixture/bmc-power"
	const workerBuild = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_operation_event_sinks(sink_id,tenant_id,project_id,endpoint_hash)
		VALUES ('redfish-events','tenant','project',decode(repeat('00',32),'hex'))`); err != nil {
		t.Fatal(err)
	}
	reviewerHash := sha256.Sum256([]byte(reviewer))
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','reviewer','service','fixture','reviewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','project','reviewer','approver')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_service_tokens(tenant_id,principal_id,token_hash,expires_at)
		VALUES ('tenant','reviewer',$1,now()+interval '10 minutes')`, reviewerHash[:]); err != nil {
		t.Fatal(err)
	}
	fixture := &redfishPowerFixture{authorityLinks: true, revokeApproval: func() error {
		_, err := db.ExecContext(ctx, `UPDATE cmp_memberships SET revision=revision+1
			WHERE (tenant_id,project_id,principal_id)=('tenant','project','reviewer')`)
		return err
	}}
	var requests atomic.Int32
	server := httptest.NewTLSServer(withRedfishSessionFixture(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fixture.serve(t, w, r)
	}, "fake-password", true))
	defer server.Close()
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 2, Config: redfish.Config{Endpoint: server.URL, Site: "lab", UUID: powerBMC,
		User: "user", Password: "fake-password", AuthMode: "session", CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}}
	path := filepath.Join(t.TempDir(), "profile.json")
	saveProfile := func() {
		t.Helper()
		data, err := json.Marshal(profile)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	saveProfile()
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	const base = "/v1/tenants/tenant/projects/"
	const project = "project"
	const actor = vSphereFixtureBearer
	call := func(p, uri, token, verb, match, key, input string, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, verb, base+p+uri, strings.NewReader(input))
		r.Header.Set("Authorization", "Bearer "+token)
		if input != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if match != "" {
			r.Header.Set("If-Match", match)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "fake-password") {
			t.Fatalf("%s %s got %d, want %d: %s", verb, uri, w.Code, code, w.Body.String())
		}
		return w
	}
	call(project, "/cloud-accounts", actor, "POST", "", "", `{"id":"bmc","provider":"redfish","credential_ref":"`+ref+`"}`, 201)
	if err := cloud.RunRedfish(ctx, db, []string{"verify-redfish", "tenant", "bmc"}, path, nil); err != nil {
		t.Fatal(err)
	}
	scan := func() {
		t.Helper()
		binding, err := identity.NewStore(db).CloudAccountBinding(ctx, "tenant", "bmc")
		if err != nil {
			t.Fatal(err)
		}
		profile.CredentialRevision = binding.Revision
		saveProfile()
		if err := cloud.RunRedfish(ctx, db, []string{"scan-redfish", "tenant", "bmc", "lab", "bare-metal"}, path, nil); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	revision := `"1"`
	submitAt := func(route, key, action string, status int) operations.Operation {
		t.Helper()
		w := call(project, route, actor, "POST", revision, key,
			`{"account":"bmc","region":"lab","asset_id":"`+powerSystem+`","action":"`+action+`"}`, status)
		var op operations.Operation
		if status == http.StatusAccepted {
			testsupport.DecodeProjectData(t, w, &op)
			if w.Header().Get("Location") != base+project+"/operations/"+op.ID {
				t.Fatal("incorrect operation receipt location")
			}
		}
		return op
	}
	submit := func(key, action string, status int) operations.Operation {
		t.Helper()
		return submitAt("/bare-metal/power", key, action, status)
	}
	submit("disabled", "power-on-bare-metal", 403)
	account := call(project, "/cloud-accounts/bmc", actor, "GET", "", "", "", 200)
	enabled := call(project, "/cloud-accounts/bmc", actor, "PATCH", account.Header().Get("ETag"), "",
		`{"action":"enable-bare-metal-power"}`, 200)
	revision = enabled.Header().Get("ETag")
	submit("stale", "power-on-bare-metal", 412)
	scan()
	op := submit("power-on", "power-on-bare-metal", 202)
	if op.ID == "" || op.Status != "awaiting_approval" || op.ResourceKind != provider.BareMetal {
		t.Fatalf("unexpected receipt: %+v", op)
	}
	api := httptest.NewServer(app)
	defer api.Close()
	var replay bytes.Buffer
	args := []string{"bare-metal-power", "tenant", project, "--idempotency-key", "power-on", "--if-match", strings.Trim(revision, `"`)}
	body := strings.NewReader(`{"account":"bmc","region":"lab","asset_id":"` + powerSystem + `","action":"power-on-bare-metal"}`)
	if err := commands.RunOperationsClient(ctx, args, api.URL, actor, body, &replay, nil); err != nil {
		t.Fatal(err)
	}
	var prior operations.Operation
	if err := json.Unmarshal(replay.Bytes(), &prior); err != nil || prior.ID != op.ID {
		t.Fatalf("CLI replay did not return the original operation: %v", err)
	}
	submit("power-on", "shutdown-bare-metal", 409)
	submit("concurrent", "shutdown-bare-metal", 409)
	call("other", "/operations/"+op.ID, actor, "GET", "", "", "", 403)
	call(project, "/operations/"+op.ID+"/approval", actor, "POST", "", "", `{"decision":"approve"}`, 403)
	store := operations.NewStore(db)
	workerDB, fault := workerDBWithLostCommitReply(t, db)
	scope := identity.Scope{Tenant: "tenant", Project: project}
	approve := func(op operations.Operation) {
		t.Helper()
		if _, err := store.Approve(ctx, reviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
			t.Fatal(err)
		}
	}
	startWorker := func() func() {
		worker, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			done <- operations.NewStore(workerDB).WithDispatchRevision(workerBuild).RunWorker(worker, func(ctx context.Context, binding identity.CloudAccountBinding) (provider.InstanceOperator, error) {
				return cloud.ConnectOperator(ctx, binding, path)
			})
		}()
		return func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not stop")
			}
		}
	}
	stopWorker := startWorker()
	defer func() { stopWorker() }()
	wait := func(op operations.Operation, status string) operations.Operation {
		t.Helper()
		return waitFixturePower(t, db, store, scope, actor, op.ID, status, true)
	}
	assertDeferred := func(op operations.Operation) {
		t.Helper()
		got := waitFixturePower(t, db, store, scope, actor, op.ID, "observing", false)
		stopWorker()
		stopWorker = startWorker()
		assertRedfishObservationDelay(t, db, got)
	}
	approve(op)
	if got := wait(op, "failed"); got.OutcomeReason != "provider_power_disabled" || fixture.writes.Load() != 0 {
		t.Fatalf("disabled worker wrote power state: %+v", got)
	}
	profile.AllowPower = true
	profile.CredentialRevision--
	saveProfile()
	before := requests.Load()
	op = submit("stale-worker-profile", "power-on-bare-metal", 202)
	approve(op)
	if got := wait(op, "failed"); got.OutcomeReason != "dispatch_unavailable" || requests.Load() != before {
		t.Fatalf("stale worker profile reached the BMC: %+v", got)
	}
	profile.CredentialRevision++
	saveProfile()
	var foreignCalls atomic.Int32
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignCalls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(foreign.Close)
	for _, tc := range []struct{ key, target string }{
		{"wrong-target", server.URL + "/redfish/v1/Systems/another/Actions/ComputerSystem.Reset"},
		{"foreign-target", foreign.URL + powerSystemPath + "/Actions/ComputerSystem.Reset"},
	} {
		op = submit(tc.key, "power-on-bare-metal", 202)
		fixture.targetOverride.Store(&tc.target)
		approve(op)
		if got := wait(op, "failed"); got.OutcomeReason != "power_target_unconfirmed" ||
			fixture.writes.Load() != 0 || foreignCalls.Load() != 0 {
			t.Fatalf("unapproved action target reached write: %+v", got)
		}
	}
	fixture.targetOverride.Store(nil)
	op = submit("revoked-approval", "power-on-bare-metal", 202)
	fixture.revoke.Store(true)
	approve(op)
	if got := wait(op, "failed"); got.OutcomeReason != "dispatch_unavailable" || fixture.writes.Load() != 0 {
		t.Fatalf("revoked approval reached write: %+v", got)
	}
	op = submit("revoked-at-final-read", "power-on-bare-metal", 202)
	fixture.changeDuringRead(db, op.ID, powerActionInfoPath, func(context.Context) error { return fixture.revokeApproval() })
	approve(op)
	if got := wait(op, "failed"); got.OutcomeReason != "dispatch_unavailable" || fixture.readHook.Load() != nil || fixture.writes.Load() != 0 {
		t.Fatalf("approval changed after dispatch record: %+v, writes=%d", got, fixture.writes.Load())
	}

	op = submit("lease-expired-at-final-read", "power-on-bare-metal", 202)
	expired := op.ID
	fixture.changeDuringRead(db, op.ID, powerActionInfoPath, func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET lease_until=clock_timestamp()-interval '1 second'
			WHERE id=$1 AND status='leased'`, expired)
		fixture.on.Store(true)
		return err
	})
	approve(op)
	if got := wait(op, "succeeded"); got.OutcomeReason != "desired_state_observed" || fixture.readHook.Load() != nil || fixture.writes.Load() != 0 {
		t.Fatalf("expired lease wrote power instead of leaving readback to the new claimant: %+v, writes=%d", got, fixture.writes.Load())
	}
	fixture.on.Store(false)

	pitrExec(t, db, `CREATE SEQUENCE fixture_redfish_confirmation_conflict;
		CREATE FUNCTION fixture_redfish_confirmation_retry() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.outcome_reason IN ('desired_state_observed','desired_boot_override_observed')
				AND NOT (SELECT is_called FROM fixture_redfish_confirmation_conflict) THEN
				PERFORM nextval('fixture_redfish_confirmation_conflict');
				RAISE EXCEPTION 'fixture Redfish confirmation serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_redfish_confirmation_retry BEFORE UPDATE OF outcome_reason ON cmp_instance_operations
			FOR EACH ROW EXECUTE FUNCTION fixture_redfish_confirmation_retry();`)
	armConfirmation := func(op operations.Operation) {
		t.Helper()
		pitrExec(t, db, `SELECT setval('fixture_redfish_confirmation_conflict',1,false)`)
		fault.replyLost.Store(false)
		var hook redfishReadHook
		hook = func(ctx context.Context, path string) error {
			if path != powerSystemPath {
				return nil
			}
			var observing bool
			if err := db.QueryRowContext(ctx, `SELECT status='observing' FROM cmp_instance_operations WHERE operation_id=$1`, op.ID).Scan(&observing); err != nil {
				return err
			}
			if observing && fixture.readHook.CompareAndSwap(&hook, nil) {
				fault.armed.Store(true)
			}
			return nil
		}
		fixture.readHook.Store(&hook)
	}
	assertConfirmation := func(op operations.Operation) {
		t.Helper()
		waitPITRDone(t, db, op.ID)
		var conflict bool
		var events int
		err := db.QueryRowContext(ctx, `SELECT (SELECT is_called FROM fixture_redfish_confirmation_conflict),count(*)
			FROM cmp_instance_operation_events AS e JOIN cmp_operation_event_outbox AS b ON b.sequence=e.event_id
			WHERE e.operation_id=$1 AND b.event_type='bare-metal.operation.succeeded'`, op.ID).Scan(&conflict, &events)
		if err != nil || !conflict || !fault.replyLost.Load() || fixture.readHook.Load() != nil || events != 1 {
			t.Fatalf("Redfish confirmation: conflict=%t lost_reply=%t events=%d err=%v", conflict, fault.replyLost.Load(), events, err)
		}
	}
	op = submit("lost-receipt", "power-on-bare-metal", 202)
	fixture.drop.Store(true)
	armConfirmation(op)
	approve(op)
	wait(op, "succeeded")
	assertConfirmation(op)
	assertRedfishPowerLedger(t, store, scope, actor, op.ID, workerBuild, "submission_outcome_unknown")
	lostOperation := op.ID
	if !fixture.on.Load() || fixture.writes.Load() != 1 {
		t.Fatal("lost receipt was not recovered through a single write")
	}
	op = submit("already-on", "power-on-bare-metal", 202)
	approve(op)
	wait(op, "succeeded")
	assertRedfishPowerLedger(t, store, scope, actor, op.ID, workerBuild, "power_already_in_state")
	if fixture.writes.Load() != 1 {
		t.Fatal("already-on system received a redundant power request")
	}
	op = submit("graceful-shutdown", "shutdown-bare-metal", 202)
	fixture.asyncReceipt.Store(true)
	approve(op)
	assertDeferred(op)
	wait(op, "succeeded")
	assertRedfishPowerLedger(t, store, scope, actor, op.ID, workerBuild, "provider_accepted")
	if fixture.on.Load() || fixture.writes.Load() != 2 {
		t.Fatal("expected one graceful shutdown request")
	}

	op = submit("resume-observation", "power-on-bare-metal", 202)
	fixture.pending.Store(true)
	approve(op)
	wait(op, "observing")
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET max_attempts=2 WHERE id=$1`, op.ID); err != nil {
		t.Fatal(err)
	}
	wait(op, "needs_review")
	if fixture.writes.Load() != 3 || fixture.on.Load() {
		t.Fatal("an unconfirmed operation was resent or reported as on")
	}
	retryPath := "/operations/" + op.ID + "/retry-observation"
	// Wait for the terminal queue receipt to commit before the independent reviewer reopens read-only observation.
	deadline, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		var queueState string
		err := db.QueryRowContext(deadline, "SELECT status FROM cmp_operation_tasks WHERE id=$1", op.ID).Scan(&queueState)
		if err != nil {
			t.Fatal(err)
		}
		if queueState == "done" {
			break
		}
		select {
		case <-deadline.Done():
			t.Fatal("missing queue receipt")
		case <-tick.C:
		}
	}
	call(project, "/operations/"+op.ID+"/resolution", reviewer, "POST", "", "",
		`{"decision":"succeeded","evidence_ref":"manual"}`, 409)
	fixture.on.Store(true)
	call(project, retryPath, reviewer, "POST", "", "", `{"evidence_ref":"redfish-case-1"}`, 200)
	wait(op, "succeeded")
	if fixture.writes.Load() != 3 {
		t.Fatal("review retry dispatched another BMC operation")
	}
	checkRedfishPXE(t, db, fixture, func() {
		profile.AllowPXE = true
		saveProfile()
	}, func(key, action string, status int) operations.Operation {
		return submitAt("/bare-metal/pxe", key, action, status)
	}, approve, wait, armConfirmation, assertConfirmation, assertDeferred)
	dial := func(args []string, token, input string, result any) error {
		var output bytes.Buffer
		if err := commands.RunOperationsClient(ctx, args, api.URL, token, strings.NewReader(input), &output, nil); err != nil {
			return err
		}
		return json.Unmarshal(output.Bytes(), result)
	}
	deployment := checkBareMetalDeployment(t, db, fixture, reviewer, api.URL, dial, func(project, uri, token, verb, input string, status int) *httptest.ResponseRecorder {
		return call(project, uri, token, verb, "", "", input, status)
	}, submitAt, approve, wait, assertDeferred)
	checkBareMetalReclaim(t, db, fixture, deployment, reviewer, revision, api.URL, dial, call, scan)
	var ownership int64
	if err := db.QueryRowContext(ctx, `SELECT revision FROM cmp_asset_ownership
		WHERE (external_id,project_id)=($1,$2)`, powerSystem, project).Scan(&ownership); err != nil {
		t.Fatal(err)
	}
	revision = strconv.Quote(strconv.FormatInt(ownership, 10))
	op = submitAt("/bare-metal/pxe", "freeze-at-final-read", provider.StageBareMetalPXE, 202)
	patches := fixture.pxeWrites.Load()
	fixture.changeDuringRead(db, op.ID, powerSystemPath, func(ctx context.Context) error {
		_, err := store.FreezeRecoveryDispatch(ctx, "fixture/redfish-final-read")
		return err
	})
	approve(op)
	if got := wait(op, "failed"); got.OutcomeReason != "dispatch_unavailable" || fixture.readHook.Load() != nil || fixture.pxeWrites.Load() != patches {
		t.Fatalf("freeze changed after dispatch record: %+v, patches=%d", got, fixture.pxeWrites.Load()-patches)
	}
	current := call(project, "/cloud-accounts/bmc", actor, "GET", "", "", "", 200)
	call(project, "/cloud-accounts/bmc", actor, "PATCH", current.Header().Get("ETag"), "",
		`{"action":"disable-bare-metal-power"}`, 200)
	var old operations.Operation
	testsupport.DecodeProjectData(t, call(project, "/operations/"+lostOperation, actor, "GET", "", "", "", 200), &old)
	if old.BareMetalPowerAdmission == nil || old.BareMetalPowerAdmission.CurrentRemoteIdentity != "" {
		t.Fatalf("operation still eligible for release after account revision changed: %+v", old.BareMetalPowerAdmission)
	}
	submit("turned-off", "shutdown-bare-metal", 403)
}

func assertRedfishPowerLedger(t *testing.T, store operations.Store, scope identity.Scope, actor, id, revision, readback string) {
	t.Helper()
	op, err := store.Get(t.Context(), actor, scope, id)
	admission := op.BareMetalPowerAdmission
	if err != nil || admission == nil || !admission.IndependentlyApproved || admission.DeploymentBoot ||
		admission.CurrentRemoteIdentity != "redfish:"+powerBMC+":lab" ||
		admission.CredentialRevision < 1 || admission.OwnershipRevision < 1 {
		t.Fatalf("missing power admission binding: %+v %v", admission, err)
	}
	page, err := store.Events(t.Context(), actor, scope, id, operations.EventCursor{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Events) != 5 || page.HasMore || page.Events[0].Status != "awaiting_approval" || page.Events[1].Status != "queued" ||
		page.Events[2].DispatchWorkerRevision != revision {
		t.Fatalf("unexpected Redfish lifecycle: %+v", page.Events)
	}
	for i, want := range []string{"dispatch_recorded", readback, "desired_state_observed"} {
		event := page.Events[i+2]
		evidence := event.PowerEvidence
		if evidence == nil || evidence.OutcomeReason != want || evidence.ProviderReceiptPresent == nil || *evidence.ProviderReceiptPresent ||
			event.CursorFingerprint != event.CursorFingerprintFor(id) {
			t.Fatalf("wrong %s evidence: %+v", want, event)
		}
	}
}
