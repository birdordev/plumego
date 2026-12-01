package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
)

const inventoryEventBridgeToken = "fixture-inventory-events-bridge-service-01"

func TestAcceptancePriorityCloudInventoryEvents(t *testing.T) {
	db, app := prepareFreshnessReport(t)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('lab','bridge','service','fixture','inventory-events');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('lab','compute','bridge','viewer'),('lab','shared','bridge','viewer');
		UPDATE cmp_inventory_schedules SET next_at=now()+interval '1 hour'`)
	sum := sha256.Sum256([]byte(inventoryEventBridgeToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','bridge',now()+interval '1 hour')`, sum[:])
	for _, vendor := range []struct{ account, region string }{{"tc", "ap-test"}, {"ali", "cn-test"}, {"hw", "cn-test"}} {
		t.Run(vendor.account, func(t *testing.T) {
			verifyInventoryEventVendor(t, app, vendor.account, vendor.region)
		})
	}
	verifyConcurrentEventReceipt(t, app)
	verifyInventoryEventRollback(t, db, app)
	verifyInventoryEventCLI(t, app)
	verifyInventoryEventAdmissionRecovery(t, db, app)
	verifyInventoryEventRevocation(t, db, app)
	verifyInventoryEventRetention(t, db, app)
	verifyInventoryEventOpenAPI(t, app)
	verifyInventoryEventRecoveryRechecksGrant(t, db, app)
}

func inventoryEventRoot(account string) string {
	return "/v1/tenants/lab/projects/compute/cloud-accounts/" + account
}

func verifyInventoryEventVendor(t *testing.T, app http.Handler, account, region string) {
	t.Helper()
	base := inventoryEventRoot(account)
	events, sources := base+"/inventory-events", base+"/inventory-event-sources"
	body := fmt.Sprintf(`{"id":"cloud-event-1","region":"%s","kind":"instance"}`, region)
	scheduleResponse(t, app, "POST", events, inventoryEventBridgeToken, "", body, 403)
	scheduleResponse(t, app, "PUT", sources+"/bridge", inventoryEventBridgeToken, `"0"`, `{"active":true}`, 403)
	scheduleResponse(t, app, "PUT", sources+"/browser", freshnessToken, `"0"`, `{"active":true}`, 403)
	scheduleResponse(t, app, "PUT", sources+"/bridge", freshnessToken, `"0"`, `{"active":true,"active":false}`, 400)
	grant := scheduleResponse(t, app, "PUT", sources+"/bridge", freshnessToken, `"0"`, `{"active":true}`, 200)
	if grant.Header().Get("ETag") != `"1"` {
		t.Fatalf("invalid grant version: %+v", grant.Header())
	}
	var page identity.AccountPage[controller.InventoryEventSource]
	testsupport.DecodeProjectData(t, scheduleResponse(t, app, "GET", sources, freshnessToken, "", "", 200), &page)
	if len(page.Items) != 1 || !page.Items[0].Active || page.Items[0].Principal != "bridge" {
		t.Fatalf("unexpected inventory event grants: %+v", page)
	}
	first := postInventoryEvent(t, app, events, body)
	replay := postInventoryEvent(t, app, events, body)
	if first.ScheduleID == "" || first.Duplicate || !replay.Duplicate ||
		first.ScheduleID != replay.ScheduleID || !first.AcceptedAt.Equal(replay.AcceptedAt) {
		t.Fatalf("event receipt changed on replay: %+v / %+v", first, replay)
	}
	scheduleResponse(t, app, "POST", events, inventoryEventBridgeToken, "", strings.Replace(body, region, "elsewhere", 1), 409)
	scheduleResponse(t, app, "POST", events, inventoryEventBridgeToken, "", `{"id":"unsupported","region":"somewhere","kind":"invalid"}`, 400)
}

func verifyConcurrentEventReceipt(t *testing.T, app http.Handler) {
	t.Helper()
	const body = `{"id":"simultaneous","region":"ap-test","kind":"instance"}`
	start := make(chan struct{})
	var deliveries sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, 8)
	for range cap(responses) {
		deliveries.Go(func() {
			<-start
			req := httptest.NewRequestWithContext(t.Context(), "POST", inventoryEventRoot("tc")+"/inventory-events", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+inventoryEventBridgeToken)
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			app.ServeHTTP(res, req)
			responses <- res
		})
	}
	close(start)
	deliveries.Wait()
	close(responses)
	accepted := 0
	for res := range responses {
		requireFreshnessStatus(t, res, http.StatusAccepted)
		var receipt controller.InventoryEventReceipt
		testsupport.DecodeProjectData(t, res, &receipt)
		if !receipt.Duplicate {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("the same event was accepted %d times", accepted)
	}
}

func verifyInventoryEventRollback(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	const body = `{"id":"roll-back","region":"cn-test","kind":"instance"}`
	path := inventoryEventRoot("hw") + "/inventory-events"
	execFreshness(t, db, `ALTER TABLE cmp_inventory_schedules ADD CONSTRAINT reject_hint_for_test
		CHECK (account_id<>'hw' OR next_at>TIMESTAMPTZ '2100-01-01 00:00:00+00') NOT VALID`)
	scheduleResponse(t, app, "POST", path, inventoryEventBridgeToken, "", body, 503)
	execFreshness(t, db, "ALTER TABLE cmp_inventory_schedules DROP CONSTRAINT reject_hint_for_test")
	if receipt := postInventoryEvent(t, app, path, body); receipt.Duplicate {
		t.Fatalf("uncommitted scheduling request left its receipt: %+v", receipt)
	}
}

func verifyInventoryEventAdmissionRecovery(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	execFreshness(t, db, `CREATE SEQUENCE fixture_inventory_event_conflict;
		CREATE TABLE fixture_event_schedule_updates (account_id text NOT NULL);
		CREATE FUNCTION fixture_record_event_schedule_update() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			INSERT INTO fixture_event_schedule_updates VALUES (NEW.account_id);
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_inventory_event_schedule_update AFTER UPDATE OF next_at,event_refresh_pending ON cmp_inventory_schedules
			FOR EACH ROW EXECUTE FUNCTION fixture_record_event_schedule_update();
		CREATE FUNCTION fixture_fail_inventory_event_commit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NOT (SELECT is_called FROM fixture_inventory_event_conflict) THEN
				PERFORM nextval('fixture_inventory_event_conflict');
				RAISE EXCEPTION 'fixture inventory event commit conflict' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE CONSTRAINT TRIGGER fixture_inventory_event_commit AFTER INSERT ON cmp_inventory_event_receipts
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.event_id='admission-recovery')
			EXECUTE FUNCTION fixture_fail_inventory_event_commit();`)
	faultDB, fault := workerDBWithLostCommitReply(t, db)
	handler, err := routers.NewAPI(faultDB, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, vendor := range []struct{ account, region string }{{"tc", "ap-test"}, {"ali", "cn-test"}, {"hw", "cn-test"}} {
		t.Run(vendor.account+"-admission-recovery", func(t *testing.T) {
			execFreshness(t, db, "ALTER SEQUENCE fixture_inventory_event_conflict RESTART WITH 1")
			path := inventoryEventRoot(vendor.account) + "/inventory-events"
			body := fmt.Sprintf(`{"id":"admission-recovery","region":"%s","kind":"instance"}`, vendor.region)
			fault.replyLost.Store(false)
			fault.armed.Store(true)
			receipt := postInventoryEvent(t, handler, path, body)
			replay := postInventoryEvent(t, app, path, body)
			var conflicted bool
			var receipts, scheduleUpdates int
			err := db.QueryRowContext(t.Context(), `SELECT is_called,
				(SELECT count(*) FROM cmp_inventory_event_receipts WHERE account_id=$1 AND event_id='admission-recovery'),
				(SELECT count(*) FROM fixture_event_schedule_updates WHERE account_id=$1)
				FROM fixture_inventory_event_conflict`, vendor.account).Scan(&conflicted, &receipts, &scheduleUpdates)
			if err != nil || !conflicted || !fault.replyLost.Load() || !receipt.Duplicate || !replay.Duplicate ||
				receipt.ScheduleID != replay.ScheduleID || !receipt.AcceptedAt.Equal(replay.AcceptedAt) ||
				receipts != 1 || scheduleUpdates != 1 {
				t.Fatalf("inventory event recovery: receipt=%+v replay=%+v conflict=%t lost_reply=%t receipts=%d schedule_updates=%d error=%v",
					receipt, replay, conflicted, fault.replyLost.Load(), receipts, scheduleUpdates, err)
			}
		})
	}
}

func verifyInventoryEventRecoveryRechecksGrant(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	faultDB, fault := workerDBWithLostCommitReply(t, db)
	handler, err := routers.NewAPI(faultDB, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	fault.onReplyLoss = func() {
		execFreshness(t, db, `UPDATE cmp_inventory_event_sources SET active=false,revision=revision+1
			WHERE (tenant_id,project_id,account_id,principal_id)=('lab','compute','hw','bridge')`)
	}
	fault.armed.Store(true)
	path := inventoryEventRoot("hw") + "/inventory-events"
	const body = `{"id":"commit-before-revocation","region":"cn-test","kind":"instance"}`
	scheduleResponse(t, handler, "POST", path, inventoryEventBridgeToken, "", body, http.StatusForbidden)
	scheduleResponse(t, app, "POST", path, inventoryEventBridgeToken, "", body, http.StatusForbidden)
	var accepted bool
	err = db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT FROM cmp_inventory_event_receipts
		WHERE account_id='hw' AND event_id='commit-before-revocation')`).Scan(&accepted)
	if err != nil || !fault.replyLost.Load() || !accepted {
		t.Fatalf("revocation race did not preserve the accepted event: receipt=%t lost_reply=%t error=%v", accepted, fault.replyLost.Load(), err)
	}
}

func verifyInventoryEventCLI(t *testing.T, app http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	run := func(token string, args []string, input, expected string) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunCloudAccountsClient(t.Context(), args, server.URL, token, strings.NewReader(input), &output, server.Client().Transport)
		if err != nil || !strings.Contains(output.String(), expected) {
			t.Fatalf("inventory event CLI %v: %v %s", args, err, output.String())
		}
	}
	run(freshnessToken, []string{"inventory-event-sources", "lab", "compute", "ali"}, "", `"principal":"bridge"`)
	run(freshnessToken, []string{"inventory-event-source-get", "lab", "compute", "ali", "bridge"}, "", `"revision":"1"`)
	run(freshnessToken, []string{"inventory-event-source-set", "lab", "compute", "ali", "bridge", "1"}, `{"active":true}`, `"revision":"1"`)
	run(inventoryEventBridgeToken, []string{"inventory-event-submit", "lab", "compute", "ali"},
		`{"id":"cloud-event-1","region":"cn-test","kind":"instance"}`, `"duplicate":true`)
}

func verifyInventoryEventRevocation(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	events, grant := inventoryEventRoot("tc")+"/inventory-events", inventoryEventRoot("tc")+"/inventory-event-sources/bridge"
	const body = `{"id":"cloud-event-1","region":"ap-test","kind":"instance"}`
	shared := "/v1/tenants/lab/projects/shared/cloud-accounts/tc/inventory-events"
	foreign := "/v1/tenants/foreign/projects/compute/cloud-accounts/tc/inventory-events"
	scheduleResponse(t, app, "POST", shared, inventoryEventBridgeToken, "", body, 403)
	scheduleResponse(t, app, "POST", foreign, inventoryEventBridgeToken, "", body, 403)
	scheduleResponse(t, app, "PUT", grant, freshnessToken, `"0"`, `{"active":false}`, 412)
	scheduleResponse(t, app, "PUT", grant, freshnessToken, `"1"`, `{"active":false}`, 200)
	scheduleResponse(t, app, "POST", events, inventoryEventBridgeToken, "", body, 403)
	scheduleResponse(t, app, "PUT", grant, freshnessToken, `"2"`, `{"active":true}`, 200)

	execFreshness(t, db, `UPDATE cmp_cloud_accounts SET project_id='shared' WHERE (tenant_id,account_id)=('lab','tc');
		UPDATE cmp_cloud_accounts SET project_id='compute' WHERE (tenant_id,account_id)=('lab','tc')`)
	scheduleResponse(t, app, "POST", events, inventoryEventBridgeToken, "", body, 403)
	revoked := scheduleResponse(t, app, "GET", grant, freshnessToken, "", "", 200)
	if revoked.Header().Get("ETag") != `"4"` || !strings.Contains(revoked.Body.String(), `"active":false`) {
		t.Fatalf("account transfer did not revoke the old source: %s", revoked.Body.String())
	}

	execFreshness(t, db, `UPDATE cmp_memberships SET active=false WHERE (tenant_id,project_id,principal_id)=('lab','compute','bridge')`)
	scheduleResponse(t, app, "POST", inventoryEventRoot("ali")+"/inventory-events", inventoryEventBridgeToken, "",
		`{"id":"cloud-event-1","region":"cn-test","kind":"instance"}`, 403)
	execFreshness(t, db, `UPDATE cmp_memberships SET active=true WHERE (tenant_id,project_id,principal_id)=('lab','compute','bridge')`)
}

func verifyInventoryEventRetention(t *testing.T, db *sql.DB, app http.Handler) {
	t.Helper()
	execFreshness(t, db, `UPDATE cmp_inventory_event_receipts SET accepted_at=now()-interval '8 days'
		WHERE account_id='ali' AND event_id='cloud-event-1'`)
	n, err := controller.NewStore(db).PurgeExpiredInventoryEvents(t.Context())
	if err != nil || n != 1 {
		t.Fatalf("cleanup returned %d: %v", n, err)
	}
	if receipt := postInventoryEvent(t, app, inventoryEventRoot("ali")+"/inventory-events",
		`{"id":"cloud-event-1","region":"cn-test","kind":"instance"}`); receipt.Duplicate {
		t.Fatalf("expired event was not pruned: %+v", receipt)
	}
}

func verifyInventoryEventOpenAPI(t *testing.T, app http.Handler) {
	t.Helper()
	response := freshnessRequest(t, app, "/openapi.json", "")
	var document openapi.Document
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	post := document.Paths["/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events"].Post
	if post == nil || len(post.Security) != 1 || post.Responses["202"].Description == "" {
		t.Fatalf("incorrect inventory event API schema: %+v", post)
	}
	if _, ok := post.Security[0]["serviceBearer"]; !ok {
		t.Fatalf("event submission security should require a service bearer: %+v", post.Security)
	}
}

func postInventoryEvent(t *testing.T, app http.Handler, path, body string) controller.InventoryEventReceipt {
	t.Helper()
	var receipt controller.InventoryEventReceipt
	testsupport.DecodeProjectData(t, scheduleResponse(t, app, "POST", path, inventoryEventBridgeToken, "", body, 202), &receipt)
	return receipt
}
