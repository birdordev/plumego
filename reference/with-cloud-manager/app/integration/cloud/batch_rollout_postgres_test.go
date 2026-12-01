package cloudtest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

const rolloutBatchPath = "/v1/tenants/tenant/projects/source/operation-batches"

func TestAcceptanceBatchOperationRolloutPreview(t *testing.T) {
	db, app, cookie := setupAccountInventory(t)
	accounts := []string{"tc", "ali", "hw"}
	input := operations.BatchInput{}
	const otherRegion = "unapproved-region"
	for i, target := range priorityRolloutTargets() {
		account := accounts[i]
		pitrExec(t, db, `UPDATE cmp_cloud_accounts SET mode='write_enabled',remote_identity=$2 WHERE (tenant_id,account_id)=('tenant',$1)`, account, target.account)
		for _, region := range []string{target.region, otherRegion} {
			pitrExec(t, db, `WITH scope AS (
				INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				SELECT tenant_id,account_id,$2,'instance',credential_revision,now()
				FROM cmp_cloud_accounts WHERE (tenant_id,account_id)=('tenant',$1) RETURNING scope_id)
				INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,$3,'fixture-instance','stopped',1 FROM scope`, account, region, target.instance)
		}
		input.Items = append(input.Items, operations.BatchItem{
			Input: operations.Input{Account: account, Region: target.region, AssetID: target.instance, Action: "start"},
		})
	}
	var assets inventory.Assets
	testsupport.DecodeProjectData(t, scheduleResponse(t, app, http.MethodGet,
		strings.TrimSuffix(rolloutBatchPath, "/operation-batches")+"/assets?kind=instance", inventoryAdminToken, "", "", http.StatusOK), &assets)
	for i, item := range input.Items {
		for _, asset := range assets.Items {
			if asset.Account == item.Account && asset.Region == item.Region && asset.ID == item.AssetID {
				input.Items[i].Revision = asset.OwnershipRevision
				break
			}
		}
		if input.Items[i].Revision < 1 {
			t.Fatalf("asset inventory did not publish an ownership revision for %+v", item)
		}
	}
	encode := func(input operations.BatchInput) []byte {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	body := encode(input)
	setPolicy := func(item int, revision, action string) {
		t.Helper()
		target := input.Items[item]
		rules := `{"rules":[]}`
		if action != "" {
			rules = `{"rules":[{"region":"` + target.Region + `","action":"` + action + `"}]}`
		}
		scheduleResponse(t, app, http.MethodPut, accountSourcePath+"/"+target.Account+"/operation-rollout", inventoryAdminToken, revision, rules, http.StatusOK)
	}
	preview := func(data []byte, ready bool, reasons ...string) {
		t.Helper()
		response := scheduleResponse(t, app, http.MethodPost, rolloutBatchPath+"/preview", inventoryAdminToken, "", string(data), http.StatusOK)
		var result operations.BatchPreview
		testsupport.DecodeProjectData(t, response, &result)
		assertBatchRolloutPreview(t, result, ready, reasons...)
	}
	preview(body, true, "ready", "ready", "ready")
	setPolicy(0, `"0"`, "start")
	setPolicy(1, `"0"`, "stop")
	setPolicy(2, `"0"`, "")
	preview(body, false, "ready", "rollout_blocked", "rollout_blocked")
	other := input.Items[0]
	other.Region = otherRegion
	preview(encode(operations.BatchInput{Items: []operations.BatchItem{other}}), false, "rollout_blocked")
	scheduleResponse(t, app, http.MethodPost, rolloutBatchPath+"/preview", inventoryViewerToken, "", string(body), http.StatusForbidden)
	restricted := scheduleResponse(t, app, http.MethodPost, strings.Replace(rolloutBatchPath, "/source/", "/dest/", 1)+"/preview",
		inventoryAdminToken, "", string(body), http.StatusOK)
	var denied operations.BatchPreview
	testsupport.DecodeProjectData(t, restricted, &denied)
	assertBatchRolloutPreview(t, denied, false, "unavailable", "unavailable", "unavailable")
	for _, item := range denied.Items {
		if item.OwnershipRevision != 0 {
			t.Fatalf("inaccessible item disclosed its current version: %+v", item)
		}
	}
	verifyBatchRolloutClients(t, app, cookie, body)
	assertBatchRolloutCounts(t, db, 0, 0)
	setPolicy(1, `"1"`, "start")
	setPolicy(2, `"1"`, "start")
	preview(body, true, "ready", "ready", "ready")
	setPolicy(2, `"2"`, "")
	submit := func(status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, rolloutBatchPath, bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+inventoryAdminToken)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "mixed-three-cloud-batch")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("submit: status=%d body=%s", response.Code, response.Body)
		}
		return response
	}
	if blocked := submit(http.StatusForbidden); !strings.Contains(blocked.Body.String(), `"index":2`) {
		t.Fatalf("submit did not identify the newly frozen item: %s", blocked.Body)
	}
	assertBatchRolloutCounts(t, db, 0, 0)
	setPolicy(2, `"3"`, "start")
	var receipt operations.BatchReceipt
	testsupport.DecodeProjectData(t, submit(http.StatusAccepted), &receipt)
	if receipt.ID == "" || !slices.EqualFunc(receipt.Operations, input.Items, func(op operations.Operation, item operations.BatchItem) bool {
		return op.Account == item.Account && op.Region == item.Region && op.AssetID == item.AssetID && op.Action == item.Action
	}) {
		t.Fatalf("accepted batch lost submission order: %+v", receipt)
	}
	assertBatchRolloutCounts(t, db, 1, 3)
}

func assertBatchRolloutPreview(t *testing.T, preview operations.BatchPreview, ready bool, reasons ...string) {
	t.Helper()
	if preview.CanSubmit != ready || len(preview.Items) != len(reasons) {
		t.Fatalf("unexpected batch eligibility: %+v", preview)
	}
	for i, reason := range reasons {
		if preview.Items[i].Index != i || preview.Items[i].Reason != reason {
			t.Fatalf("unexpected item %d, want %s: %+v", i, reason, preview.Items[i])
		}
	}
}

func verifyBatchRolloutClients(t *testing.T, app http.Handler, cookie string, body []byte) {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, rolloutBatchPath+"/preview", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://accounts.example.test")
	request.Header.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(cookie))
	request.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: cookie})
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("browser preview: %d %s", response.Code, response.Body)
	}
	var preview operations.BatchPreview
	testsupport.DecodeProjectData(t, response, &preview)
	assertBatchRolloutPreview(t, preview, false, "ready", "rollout_blocked", "rollout_blocked")
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), []string{"preview-batch", "tenant", "source"}, server.URL,
		inventoryAdminToken, bytes.NewReader(body), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(output.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	assertBatchRolloutPreview(t, preview, false, "ready", "rollout_blocked", "rollout_blocked")
}

func assertBatchRolloutCounts(t *testing.T, db *sql.DB, batches, operations int) {
	t.Helper()
	var gotBatches, gotOperations, tasks, events int
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM cmp_operation_batches),
		(SELECT count(*) FROM cmp_instance_operations),(SELECT count(*) FROM cmp_operation_tasks),
		(SELECT count(*) FROM cmp_instance_operation_events)`).Scan(&gotBatches, &gotOperations, &tasks, &events)
	if err != nil || gotBatches != batches || gotOperations != operations || tasks != operations || events != operations {
		t.Fatalf("batch state: batches=%d operations=%d tasks=%d events=%d error=%v", gotBatches, gotOperations, tasks, events, err)
	}
}
