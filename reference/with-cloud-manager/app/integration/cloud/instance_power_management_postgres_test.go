package cloudtest

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInstancePowerManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	const project = "/v1/tenants/tenant/projects/source"
	const modePath = project + "/assets/instances/instance-a/power-management"
	for _, tc := range []struct{ account, region string }{{"tc", "ap-test"}, {"ali", "cn-test"}, {"hw", "cn-north-4"}} {
		t.Run(tc.account, func(t *testing.T) {
			verifyModeFixture(t, db, tc.account)
			accountInventoryCall(t, api, accountSourcePath+"/"+tc.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
			execFreshness(t, db, `INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
				VALUES ('tenant',$1,$2,'instance',1,now())`, tc.account, tc.region)
			execFreshness(t, db, `INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,'instance-a','instance','running',generation FROM cmp_inventory_scopes WHERE account_id=$1`, tc.account)
			path := modePath + "?account=" + tc.account + "&region=" + tc.region
			read := scheduleResponse(t, api, "GET", path, inventoryViewerToken, "", "", 200)
			var initial inventory.PowerManagement
			testsupport.DecodeProjectData(t, read, &initial)
			if read.Header().Get("ETag") != `"0"` || initial.Mode != "account" || initial.OwnershipRevision < 1 {
				t.Fatalf("legacy mode is not readable: %+v", initial)
			}
			config := func(mode string, revision int64) string {
				return fmt.Sprintf(`{"mode":%q,"ownership_revision":"%d"}`, mode, revision)
			}
			external := config("external", initial.OwnershipRevision)
			observe := config("observe", initial.OwnershipRevision)
			platform := config("platform", initial.OwnershipRevision)
			scheduleResponse(t, api, "PUT", path, inventoryViewerToken, `"0"`, external, 403)
			scheduleResponse(t, api, "PUT", strings.Replace(path, "/source/", "/dest/", 1), inventoryAdminToken, `"0"`, external, 403)
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"0"`, config("external", initial.OwnershipRevision+1), 412)
			var out bytes.Buffer
			if err := commands.RunDesiredPowerClient(t.Context(), []string{"power-management-set", "tenant", "source", tc.account, tc.region, "instance-a", "0"},
				server.URL, inventoryAdminToken, strings.NewReader(external), &out, server.Client().Transport); err != nil ||
				!strings.Contains(out.String(), `"mode":"external"`) {
				t.Fatalf("CLI did not set power mode: %v %s", err, out.String())
			}
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"0"`, platform, 412)
			operation := fmt.Sprintf(`{"account":%q,"region":%q,"asset_id":"instance-a","action":"reboot"}`, tc.account, tc.region)
			revision := strconv.FormatInt(initial.OwnershipRevision, 10)
			requestPowerOperation(t, api, project+"/instance-operations", "external-"+tc.account, revision, operation, 409)
			batch := `{"items":[` + strings.Replace(operation, `"action"`, `"ownership_revision":`+revision+`,"action"`, 1) + `]}`
			requestPowerOperation(t, api, project+"/operation-batches", "external-batch-"+tc.account, revision, batch, 409)
			correction := fmt.Sprintf(`{"account":%q,"region":%q,"asset_id":"instance-a","desired_revision":"1","desired_state":"running","observed_at":"2026-01-01T00:00:00Z"}`, tc.account, tc.region)
			requestPowerOperation(t, api, project+"/instances/power-correction", "external-correction-"+tc.account, revision, correction, 409)
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"1"`, observe, 200)
			requestPowerOperation(t, api, project+"/instance-operations", "observe-"+tc.account, revision, operation, 409)
			approveManagementChange(t, api, path, `"2"`, platform)
			admitted := requestPowerOperation(t, api, project+"/instance-operations", "platform-"+tc.account, revision, operation, 202)
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"3"`, observe, 409)
			var audits int
			err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
				WHERE account_id=$1 AND action='set-instance-power-management'`, tc.account).Scan(&audits)
			if err != nil || audits != 3 {
				t.Fatalf("expected exactly three audited mode transitions: %d %v", audits, err)
			}
			if tc.account == "tc" {
				var accepted operations.Operation
				testsupport.DecodeProjectData(t, admitted, &accepted)
				verifyManagedInstanceDispatch(t, db, accepted.ID)
			}
		})
	}
}

func requestPowerOperation(t *testing.T, api http.Handler, path, key, revision, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+inventoryAdminToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("If-Match", strconv.Quote(revision))
	request.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != status {
		t.Fatalf("operation %s returned %d, want %d: %s", path, response.Code, status, response.Body)
	}
	return response
}

func verifyManagedInstanceDispatch(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	// 模拟旧版受理路径在未校验管理模式时写入队列。
	execFreshness(t, db, `UPDATE cmp_instance_power_management SET mode='external' WHERE scope_id=(
		SELECT scope_id FROM cmp_instance_operations WHERE operation_id=$1)`, id)
	assertManagedDispatchBlocked(t, db, id)
}

func assertManagedDispatchBlocked(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var connections atomic.Int64
	done := make(chan error, 1)
	go func() {
		done <- operations.NewStore(db).RunWorker(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
			connections.Add(1)
			return nil, identity.ErrForbidden
		})
	}()
	waitPITRDone(t, db, id)
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var status, reason string
	err := db.QueryRowContext(t.Context(), `SELECT status,outcome_reason FROM cmp_instance_operations WHERE operation_id=$1`, id).
		Scan(&status, &reason)
	if err != nil || connections.Load() != 0 || status != "failed" || reason != "dispatch_unavailable" {
		t.Fatalf("protected operation reached dispatch: status=%s reason=%s connections=%d err=%v", status, reason, connections.Load(), err)
	}
}
