package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/openapi"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider/redfish"
)

func TestAcceptanceRedfishInventoryEvents(t *testing.T) {
	db, app := prepareFreshnessReport(t)
	const remote = "redfish:" + powerBMC + ":lab"
	const ref = "bmc/fixture-event-relay"
	const relay = "event-relay"
	execFreshness(t, db, `UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('lab','event-relay','service','fixture','redfish');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('lab','compute','event-relay','viewer'),('lab','shared','event-relay','viewer');
		UPDATE cmp_inventory_schedules SET next_at=now()+interval '1 hour'`)
	sum := sha256.Sum256([]byte(inventoryEventBridgeToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','event-relay',now()+interval '1 hour')`, sum[:])
	execFreshness(t, db, `INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('lab','bmc','compute','redfish',$1,$2,'read_only')`, remote, ref)
	base := inventoryEventRoot("bmc")
	path, grant := base+"/inventory-events/redfish", base+"/inventory-event-sources/"+relay
	const recordStart = `{"Context":"` + remote + `","OriginOfCondition":{"@odata.id":"/redfish/v1/Systems/fixture"},"EventId":"`
	const sample = `{"Events":[` + recordStart + `sample"}]}`
	post := func(path, token, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return scheduleResponse(t, app, http.MethodPost, path, token, "", body, status)
	}
	post(path, "", sample, 401)
	post(path, inventoryEventBridgeToken, sample, 403)
	scheduleResponse(t, app, http.MethodPut, grant, freshnessToken, `"0"`, `{"active":true}`, 200)
	post(path, inventoryEventBridgeToken, sample, 409)
	post(strings.Replace(path, "/compute/", "/shared/", 1), inventoryEventBridgeToken, sample, 403)
	post(path, inventoryEventBridgeToken, strings.Replace(sample, remote, remote+"-foreign", 1), 403)
	post(path, inventoryEventBridgeToken, strings.Replace(sample, `"EventId":"sample"`, `"EventId":"repeat","EventId":"sample"`, 1), 400)
	post(path, inventoryEventBridgeToken, sample+strings.Repeat(" ", 1<<20), 413)
	post(path, inventoryEventBridgeToken, `{"Events":[`+recordStart+`valid"},{"Context":"other-site"}]}`, 403)
	const manager = `{"Context":"` + remote + `","OriginOfCondition":{"@odata.id":"/redfish/v1/Managers/bmc"}}`
	var ignored controller.RedfishInventoryEventReceipt
	testsupport.DecodeProjectData(t, post(path, inventoryEventBridgeToken, `{"Events":[`+manager+`]}`, 202), &ignored)
	if ignored.Ignored != 1 || ignored.ScheduleID != "" {
		t.Fatalf("unrelated notice queued a scan: %+v", ignored)
	}
	schedule := decodeSchedule(t, post(base+"/inventory-schedules", freshnessToken, `{"region":"lab","kind":"bare-metal","interval_seconds":300,"enabled":true}`, 201))
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET next_at=now()+interval '1 hour' WHERE schedule_id=$1::bigint`, schedule.ID)
	verify := func(token, principal, eventID string) (controller.RedfishDeliveryEvidence, error) {
		return verifyRedfishDelivery(t, db, token, "bmc", principal, eventID)
	}
	if _, err := verify(freshnessToken, relay, "never-delivered"); !errors.Is(err, controller.ErrRedfishDeliveryMissing) {
		t.Fatalf("absent receipt returned %v", err)
	}

	fixture := &redfishPowerFixture{}
	bmc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fixture.serve(t, w, r) }))
	defer bmc.Close()
	profile := cloud.RedfishProfile{Ref: ref, CredentialRevision: 1, Config: redfish.Config{Endpoint: bmc.URL, Site: "lab", UUID: powerBMC,
		User: "reader", Password: "fake-password", CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bmc.Certificate().Raw}))}}
	profilePath := filepath.Join(t.TempDir(), "redfish.json")
	data, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := cloud.RunRedfish(t.Context(), db, []string{"scan-redfish", "lab", "bmc", "lab", "bare-metal"}, profilePath, nil); err != nil {
		t.Fatal(err)
	}
	assertRedfishEventPower(t, db, "off")
	releaseFrom := time.Now().UTC().Truncate(time.Microsecond)
	hardware := captureRedfishDeliveryHardware(t, db, profilePath)
	fixture.on.Store(true)
	const first = recordStart + `first"}`
	const second = recordStart + `second"}`
	const batch = `{"@odata.type":"#Event.v1_11_0.Event","Events":[` + first + `,` + second + `,` + first + `,` + manager + `]}`
	var receipt controller.RedfishInventoryEventReceipt
	testsupport.DecodeProjectData(t, post(path, inventoryEventBridgeToken, batch, 202), &receipt)
	if receipt.ScheduleID != schedule.ID || receipt.Accepted != 2 || receipt.Duplicates != 1 || receipt.Ignored != 1 {
		t.Fatalf("incorrect Redfish event receipt: %+v", receipt)
	}
	const repacked = `{"Events":[` + second + `,` + first + `,` + recordStart + `third"}]}`
	testsupport.DecodeProjectData(t, post(path, inventoryEventBridgeToken, repacked, 202), &receipt)
	if receipt.ScheduleID != schedule.ID || receipt.Accepted != 1 || receipt.Duplicates != 2 || receipt.Ignored != 0 {
		t.Fatalf("repacked Redfish events were not deduplicated: %+v", receipt)
	}
	verifyConcurrentRedfishDelivery(t, app, path, `{"Events":[`+first+`,`+recordStart+`simultaneous"}]}`, schedule.ID)
	assertRedfishEventPower(t, db, "off")
	if _, err := verify(freshnessToken, relay, "first"); !errors.Is(err, controller.ErrRedfishDeliveryPending) {
		t.Fatalf("a manual scan qualified for delivery evidence: %v", err)
	}
	var durable int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_inventory_event_receipts WHERE account_id='bmc' AND region='lab' AND kind='bare-metal'
		AND event_id LIKE 'native:redfish:%'`).Scan(&durable); err != nil || durable != 4 {
		t.Fatalf("incorrect durable receipt count: %d %v", durable, err)
	}
	stop, wait := runManagedSchedule(t, db, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	waitSiteScheduleOutcome(t, db, schedule.ID, "success")
	stop()
	wait()
	assertRedfishEventPower(t, db, "on")
	evidence, err := verify(freshnessToken, relay, "first")
	if err != nil || evidence.ScanFence <= evidence.ReceiptFence || evidence.ScanStartedAt.Before(evidence.AcceptedAt) {
		t.Fatalf("expected causal evidence for the first event: %+v %v", evidence, err)
	}
	var originalDelivery redfish.EventDelivery
	if err := json.Unmarshal([]byte(batch), &originalDelivery); err != nil {
		t.Fatal(err)
	}
	digest, err := originalDelivery.Digest()
	if err != nil || evidence.DeliverySHA256 != digest {
		t.Fatalf("repackaged retry did not preserve the first accepted batch digest: %s %v", evidence.DeliverySHA256, err)
	}
	if _, err := verify(inventoryEventBridgeToken, relay, "first"); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("event source gained access to project evidence: %v", err)
	}
	if fixture.writes.Load() != 0 || fixture.pxeWrites.Load() != 0 {
		t.Fatal("event refresh attempted a BMC write")
	}
	verifyRedfishEventCLIAndContract(t, app, repacked, schedule.ID)
	var future bool
	if err := db.QueryRowContext(t.Context(), `SELECT next_at>clock_timestamp() FROM cmp_inventory_schedules WHERE schedule_id=$1::bigint`, schedule.ID).
		Scan(&future); err != nil || !future {
		t.Fatalf("duplicate delivery advanced the completed schedule: %t %v", future, err)
	}
	legacy, err := verify(freshnessToken, relay, "second")
	if err != nil {
		t.Fatal(err)
	}
	// 模拟升级前已经完成盘点，但回执还没有固定证明的情况。
	execFreshness(t, db, `UPDATE cmp_inventory_event_receipts SET redfish_scan_fence=NULL,redfish_scan_generation=NULL,
		redfish_scan_started_at=NULL,redfish_scan_completed_at=NULL WHERE event_id=$1`, legacy.ReceiptID)
	if current, err := verify(freshnessToken, relay, "second"); err != nil || current != legacy {
		t.Fatalf("升级前证据无法从现有盘点记录读取: %v", err)
	}
	verifyRedfishEventDuringScan(t, db, app, path, relay, recordStart, cloud.InventoryScheduleExecutor(db, map[string]string{ref: profilePath}, nil))
	if current, err := verify(freshnessToken, relay, "first"); err != nil || current != evidence {
		t.Fatalf("后续盘点改写了首次送达证据，首次代次 %d，当前代次 %d，错误 %v", evidence.ScanGeneration, current.ScanGeneration, err)
	}
	if current, err := verify(freshnessToken, relay, "second"); err != nil || current != legacy {
		t.Fatalf("覆盖旧盘点记录时未保留升级前证据，原代次 %d，当前代次 %d，错误 %v", legacy.ScanGeneration, current.ScanGeneration, err)
	}
	verifyRelease := prepareRedfishEventOnlyRelease(t, app, releaseFrom, hardware, evidence, []byte(batch))
	verifyRelease("")
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET enabled=false WHERE schedule_id=$1::bigint`, schedule.ID)
	if _, err := verify(freshnessToken, relay, "first"); !errors.Is(err, identity.ErrAccountConflict) {
		t.Fatalf("disabled plan still verified delivery: %v", err)
	}
	verifyRelease("redfish_event_delivery_live_receipt_unverified")
	testsupport.DecodeProjectData(t, post(path, inventoryEventBridgeToken, repacked, 202), &receipt)
	if receipt.Duplicates != 3 || receipt.Accepted != 0 {
		t.Fatalf("disabled plan lost its existing receipts: %+v", receipt)
	}
	post(path, inventoryEventBridgeToken, sample, 409)
	execFreshness(t, db, `UPDATE cmp_inventory_schedules SET enabled=true WHERE schedule_id=$1::bigint`, schedule.ID)
	scheduleResponse(t, app, http.MethodPut, grant, freshnessToken, `"1"`, `{"active":false}`, 200)
	post(path, inventoryEventBridgeToken, repacked, 403)
	if _, err := verify(freshnessToken, relay, "first"); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("revoked source still verified delivery: %v", err)
	}
	verifyRelease("redfish_event_delivery_live_receipt_unverified")
	scheduleResponse(t, app, http.MethodPut, grant, freshnessToken, `"2"`, `{"active":true}`, 200)
	if _, err := verify(freshnessToken, relay, "first"); !errors.Is(err, identity.ErrAccountStale) {
		t.Fatalf("new source generation reused the original receipt: %v", err)
	}
}

func verifyRedfishDelivery(t *testing.T, db *sql.DB, token, account, principal, eventID string) (controller.RedfishDeliveryEvidence, error) {
	t.Helper()
	args := []string{"lab", "compute", account, "lab", principal, eventID}
	if !cloudmanager.ValidCommand(append([]string{"verify-redfish-event-delivery"}, args...)) {
		t.Fatal("startup rejected Redfish event delivery verification")
	}
	var output bytes.Buffer
	if err := cloud.RunRedfishDeliveryEvidence(t.Context(), db, args, token, &output); err != nil {
		if output.Len() != 0 {
			t.Fatal("failed verification wrote evidence")
		}
		return controller.RedfishDeliveryEvidence{}, err
	}
	var report struct {
		Verification string
		controller.RedfishDeliveryEvidence
	}
	if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Verification != "verified" {
		t.Fatalf("invalid event evidence: %v", err)
	}
	return report.RedfishDeliveryEvidence, nil
}

func verifyConcurrentRedfishDelivery(t *testing.T, app http.Handler, path, body, schedule string) {
	t.Helper()
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 4)
	var deliveries sync.WaitGroup
	for range cap(responses) {
		deliveries.Go(func() {
			<-start
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+inventoryEventBridgeToken)
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			app.ServeHTTP(response, req)
			responses <- response
		})
	}
	close(start)
	deliveries.Wait()
	close(responses)
	var accepted int
	for response := range responses {
		if response.Code != 202 {
			t.Fatalf("concurrent event delivery returned %d: %s", response.Code, response.Body)
		}
		var receipt controller.RedfishInventoryEventReceipt
		testsupport.DecodeProjectData(t, response, &receipt)
		if receipt.ScheduleID != schedule || receipt.Accepted+receipt.Duplicates != 2 {
			t.Fatalf("incorrect concurrent receipt: %+v", receipt)
		}
		accepted += receipt.Accepted
	}
	if accepted != 1 {
		t.Fatalf("accepted %d copies of the same new event", accepted)
	}
}

func assertRedfishEventPower(t *testing.T, db *sql.DB, want string) {
	t.Helper()
	var status string
	err := db.QueryRowContext(t.Context(), `SELECT o.status FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING(scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,s.kind,o.external_id)=('lab','bmc','lab','bare-metal',$1)`, powerSystem).Scan(&status)
	if err != nil || status != want {
		t.Fatalf("unexpected inventoried power: %q, want %q, %v", status, want, err)
	}
}

func verifyRedfishEventCLIAndContract(t *testing.T, app http.Handler, body, schedule string) {
	t.Helper()
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	err := commands.RunCloudAccountsClient(t.Context(), []string{"inventory-event-submit-redfish", "lab", "compute", "bmc"},
		server.URL, inventoryEventBridgeToken, strings.NewReader(body), &output, server.Client().Transport)
	var receipt controller.RedfishInventoryEventReceipt
	if err != nil || json.Unmarshal(output.Bytes(), &receipt) != nil || receipt.Duplicates != 3 || receipt.ScheduleID != schedule {
		t.Fatalf("unexpected CLI response: %s %v", output.String(), err)
	}
	response := freshnessRequest(t, app, "/openapi.json", "")
	var document openapi.Document
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	post := document.Paths["/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/redfish"].Post
	if post == nil || post.RequestBody == nil || len(post.Security) != 1 || post.OperationID != "submitRedfishInventoryEvents" {
		t.Fatalf("invalid OpenAPI Redfish operation: %+v", post)
	}
	if _, present := post.Security[0]["serviceBearer"]; !present {
		t.Fatal("Redfish deliveries require a service credential in OpenAPI")
	}
	get := document.Paths["/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-events/redfish/evidence"].Get
	if get == nil || get.OperationID != "getRedfishDeliveryEvidence" || len(get.Security) != 1 || get.RequestBody != nil {
		t.Fatalf("invalid OpenAPI Redfish evidence operation: %+v", get)
	}
	if _, present := get.Security[0]["serviceBearer"]; !present {
		t.Fatal("Redfish evidence requires a service credential in OpenAPI")
	}
}
