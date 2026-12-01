package cloudtest

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceInstanceLifecycleManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	const project = "/v1/tenants/tenant/projects/source"
	const instanceOps = project + "/instance-operations"
	for _, tc := range []struct {
		account, region, vm, disk, unbound, port string
	}{
		{"tc", "ap-guangzhou", "ins-lifecycle", "disk-lifecycle", "UNBIND", ""},
		{"ali", "cn-hangzhou", "i-lifecycle", "d-lifecycle", "Available", ""},
		{"hw", "cn-north-4", "3ecc3178-c9b8-472e-b20d-cba4dda71234", "c800dc56-d196-4d6e-a54b-75dc30ee5678", "DOWN", "480477fb-b411-4933-8178-fd2bd78d0001"},
	} {
		t.Run(tc.account, func(t *testing.T) {
			verifyModeFixture(t, db, tc.account)
			accountInventoryCall(t, api, accountSourcePath+"/"+tc.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
			execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				SELECT tenant_id,account_id,$2,kind,credential_revision,now()
				FROM cmp_cloud_accounts CROSS JOIN (VALUES ('instance'),('volume'),('elastic-ip')) AS catalog(kind)
				WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.region)
			execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,public_addresses)
				SELECT scope_id,CASE kind WHEN 'instance' THEN $2 WHEN 'volume' THEN $3 ELSE 'eip-lifecycle' END,
				'asset',CASE kind WHEN 'elastic-ip' THEN $4 ELSE 'stopped' END,generation,
				CASE kind WHEN 'elastic-ip' THEN '["203.0.113.2"]'::jsonb ELSE '[]'::jsonb END
				FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.vm, tc.disk, tc.unbound)
			query := url.Values{"account": {tc.account}, "region": {tc.region}}
			path := project + "/assets/instances/" + tc.vm + "/power-management?" + query.Encode()
			read := scheduleResponse(t, api, "GET", path, inventoryViewerToken, "", "", 200)
			var initial inventory.PowerManagement
			testsupport.DecodeProjectData(t, read, &initial)
			if initial.Coverage != "power" {
				t.Fatalf("unexpected initial coverage: %+v", initial)
			}
			revision := strconv.FormatInt(initial.OwnershipRevision, 10)
			asset := fmt.Sprintf(`"account":%q,"region":%q,"asset_id":%q`, tc.account, tc.region, tc.vm)
			resize := fmt.Sprintf(`{%s,"current_type":"small","target_type":"large","accept_auto_start":%t}`, asset, tc.account == "tc")
			change := func(mode, coverage, etag string, status int) *inventory.PowerManagement {
				t.Helper()
				body, err := json.Marshal(inventory.PowerManagementInput{
					Mode: mode, Coverage: coverage, OwnershipRevision: initial.OwnershipRevision,
				})
				if err != nil {
					t.Fatal(err)
				}
				response := scheduleResponse(t, api, "PUT", path, inventoryAdminToken, etag, string(body), status)
				var result inventory.PowerManagement
				if status == 200 {
					testsupport.DecodeProjectData(t, response, &result)
				}
				return &result
			}
			change("external", "unknown", `"0"`, 400)
			change("external", "power", `"0"`, 200)
			query.Set("asset_id", tc.vm)
			preview := func(want bool) {
				t.Helper()
				response := scheduleResponse(t, api, "GET", instanceOps+"/deletion-preview?"+query.Encode(), inventoryAdminToken, "", "", 200)
				var result operations.DeletionPreview
				testsupport.DecodeProjectData(t, response, &result)
				if result.Protected != want {
					t.Fatalf("unexpected deletion protection: %+v", result)
				}
			}
			preview(false)
			if tc.account == "tc" {
				requestPowerOperation(t, api, project+"/instances/resize", "auto-start-tc", revision, resize, 409)
			}
			change("external", "lifecycle", `"1"`, 200)
			preview(true)
			// 旧客户端省略 coverage 更新模式时，应保留已扩大的覆盖范围。
			if result := change("observe", "", `"2"`, 200); result.Coverage != "lifecycle" || result.Revision != 3 {
				t.Fatalf("legacy update changed lifecycle coverage: %+v", result)
			}
			volume := fmt.Sprintf(`, "volume_id":%q,"volume_revision":%s`, tc.disk, revision)
			attach := `{` + asset + `,"action":"attach-volume"` + volume + `}`
			requestPowerOperation(t, api, instanceOps, "attach-"+tc.account, revision, attach, 409)
			batch := `{"items":[` + strings.TrimSuffix(attach, "}") + `,"ownership_revision":` + revision + `}]}`
			requestPowerOperation(t, api, project+"/operation-batches", "batch-"+tc.account, revision, batch, 409)
			requestPowerOperation(t, api, instanceOps, "detach-"+tc.account, revision,
				`{`+asset+`,"action":"detach-volume","guest_unmounted":true`+volume+`}`, 409)
			if tc.account != "tc" {
				requestPowerOperation(t, api, instanceOps, "delete-"+tc.account, revision, `{`+asset+`,"action":"delete"}`, 409)
			}
			requestPowerOperation(t, api, instanceOps+"/retire", "retire-"+tc.account, revision,
				fmt.Sprintf(`{%s,"system_disk_id":%q,"confirm_asset_id":%q}`, asset, tc.disk, tc.vm), 409)
			requestPowerOperation(t, api, project+"/instances/resize", "resize-"+tc.account, revision, resize, 409)
			bindPath := project + "/network-operations/bind-elastic-ip"
			bind := fmt.Sprintf(`{"account":%q,"region":%q,"asset_id":"eip-lifecycle","public_address":"203.0.113.2",
				"instance_id":%q,"instance_revision":%s,"port_id":%q}`, tc.account, tc.region, tc.vm, revision, tc.port)
			requestPowerOperation(t, api, bindPath, "bind-"+tc.account, revision, bind, 409)
			approveManagementChange(t, api, path, `"3"`, fmt.Sprintf(`{"mode":"platform","coverage":"lifecycle","ownership_revision":%q}`, revision))
			admitted := requestPowerOperation(t, api, instanceOps, "platform-attach-"+tc.account, revision, attach, 202)
			change("observe", "power", `"4"`, 409)
			var auditCount int
			err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
				WHERE account_id=$1 AND action='set-instance-lifecycle-management'`, tc.account).Scan(&auditCount)
			if err != nil || auditCount != 3 {
				t.Fatalf("lifecycle writes were not audited: count=%d err=%v", auditCount, err)
			}
			if tc.account == "tc" {
				var accepted operations.Operation
				testsupport.DecodeProjectData(t, admitted, &accepted)
				verifyManagedInstanceDispatch(t, db, accepted.ID)
				approveManagementChange(t, api, path, `"4"`, fmt.Sprintf(`{"mode":"platform","coverage":"lifecycle","ownership_revision":%q}`, revision))
				requestPowerOperation(t, api, bindPath, "platform-bind-"+tc.account, revision, bind, 202)
				change("external", "lifecycle", `"5"`, 409)
			}
		})
	}
}
