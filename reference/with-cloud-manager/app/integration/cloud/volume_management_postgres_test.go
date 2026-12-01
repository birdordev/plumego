package cloudtest

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceVolumeManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	const project = "/v1/tenants/tenant/projects/source"
	for _, tc := range []struct{ account, region, vm, disk, stopped string }{
		{"tc", "ap-guangzhou", "ins-managed", "disk-managed", "STOPPED"},
		{"ali", "cn-hangzhou", "i-managed", "d-managed", "Stopped"},
		{"hw", "cn-north-4", "3ecc3178-c9b8-472e-b20d-cba4dda71234", "c800dc56-d196-4d6e-a54b-75dc30ee5678", "SHUTOFF"},
	} {
		t.Run(tc.account, func(t *testing.T) {
			verifyModeFixture(t, db, tc.account)
			accountInventoryCall(t, api, accountSourcePath+"/"+tc.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
			execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				SELECT tenant_id,account_id,$2,kind,credential_revision,now()
				FROM cmp_cloud_accounts CROSS JOIN (VALUES ('instance'),('volume')) AS catalog(kind)
				WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.region)
			execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links)
				SELECT scope_id,CASE kind WHEN 'instance' THEN $2 ELSE $3 END,'asset',$4,generation,
					CASE WHEN kind='instance' THEN jsonb_build_array(jsonb_build_object('kind','volume','id',$3::text,'relation','uses'))
						 ELSE '[]'::jsonb END
				FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.vm, tc.disk, tc.stopped)
			path := project + "/assets/volumes/" + tc.disk + "/management?account=" + tc.account + "&region=" + tc.region
			var initial inventory.ManagementMode
			testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", path, inventoryViewerToken, "", "", 200), &initial)
			if initial.Mode != "account" || initial.Revision != 0 {
				t.Fatalf("unexpected volume mode: %+v", initial)
			}
			revision := strconv.FormatInt(initial.OwnershipRevision, 10)
			input := func(mode string) string { return fmt.Sprintf(`{"mode":%q,"ownership_revision":%q}`, mode, revision) }
			scheduleResponse(t, api, "PUT", path, inventoryViewerToken, `"0"`, input("external"), 403)
			scheduleResponse(t, api, "GET", strings.Replace(path, "/source/", "/dest/", 1), inventoryAdminToken, "", "", 403)
			var output bytes.Buffer
			if err := commands.RunVolumeManagementClient(t.Context(), []string{"volume-management-set", "tenant", "source", tc.account, tc.region, tc.disk, "0"},
				server.URL, inventoryAdminToken, strings.NewReader(input("external")), &output, server.Client().Transport); err != nil ||
				!strings.Contains(output.String(), `"mode":"external"`) {
				t.Fatalf("set volume mode through CLI: %v %s", err, output.String())
			}
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"0"`, input("platform"), 412)
			asset := fmt.Sprintf(`"account":%q,"region":%q,"asset_id":%q`, tc.account, tc.region, tc.vm)
			disk := fmt.Sprintf(`"account":%q,"region":%q,"asset_id":%q`, tc.account, tc.region, tc.disk)
			volume := fmt.Sprintf(`"volume_id":%q,"volume_revision":%s`, tc.disk, revision)
			attach := `{` + asset + `,"action":"attach-volume",` + volume + `}`
			requestPowerOperation(t, api, project+"/instance-operations", "attach-"+tc.account, revision, attach, 409)
			requestPowerOperation(t, api, project+"/instance-operations", "detach-"+tc.account, revision,
				`{`+asset+`,"action":"detach-volume","guest_unmounted":true,`+volume+`}`, 409)
			batch := `{"items":[` + strings.TrimSuffix(attach, "}") + `,"ownership_revision":` + revision + `}]}`
			requestPowerOperation(t, api, project+"/operation-batches", "batch-"+tc.account, revision, batch, 409)
			requestPowerOperation(t, api, project+"/volumes/resize", "resize-"+tc.account, revision,
				`{`+disk+`,"current_gib":10,"target_gib":20}`, 409)
			requestPowerOperation(t, api, project+"/volumes/release", "release-"+tc.account, revision,
				fmt.Sprintf(`{%s,"size_gib":10,"confirm_asset_id":%q}`, disk, tc.disk), 409)
			requestPowerOperation(t, api, project+"/snapshots/rollback", "rollback-"+tc.account, revision,
				fmt.Sprintf(`{"account":%q,"region":%q,"asset_id":"snap-managed","volume_id":%q,"confirm_overwrite":true}`, tc.account, tc.region, tc.disk), 409)
			requestPowerOperation(t, api, project+"/instance-operations/retire", "retire-"+tc.account, revision,
				fmt.Sprintf(`{%s,"system_disk_id":%q,"confirm_asset_id":%q}`, asset, tc.disk, tc.vm), 409)
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"1"`, input("observe"), 200)
			requestPowerOperation(t, api, project+"/instance-operations", "observe-"+tc.account, revision, attach, 409)
			approveManagementChange(t, api, path, `"2"`, input("platform"))
			admitted := requestPowerOperation(t, api, project+"/instance-operations", "platform-"+tc.account, revision, attach, 202)
			scheduleResponse(t, api, "PUT", path, inventoryAdminToken, `"3"`, input("observe"), 409)
			var audited int
			err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
				WHERE account_id=$1 AND action='set-volume-management'`, tc.account).Scan(&audited)
			if err != nil || audited != 3 {
				t.Fatalf("unexpected volume audit count: %d %v", audited, err)
			}
			if tc.account == "tc" {
				var operation operations.Operation
				testsupport.DecodeProjectData(t, admitted, &operation)
				execFreshness(t, db, `UPDATE cmp_asset_management_modes SET mode='external' WHERE external_id=$1`, tc.disk)
				assertManagedDispatchBlocked(t, db, operation.ID)
			}
		})
	}
}
