package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceNetworkManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	const project = "/v1/tenants/tenant/projects/source"
	const operationsPath = project + "/network-operations"
	for _, tc := range []struct{ account, region, vpc, subnet, group string }{
		{"tc", "ap-guangzhou", "vpc-managed", "subnet-managed", "sg-managed"},
		{"ali", "cn-hangzhou", "vpc-managed", "vsw-managed", "sg-managed"},
		{"hw", "cn-north-4", "20000000-0000-4000-8000-000000000010", "20000000-0000-4000-8000-000000000011", "20000000-0000-4000-8000-000000000012"},
	} {
		t.Run(tc.account, func(t *testing.T) {
			verifyModeFixture(t, db, tc.account)
			accountInventoryCall(t, api, accountSourcePath+"/"+tc.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
			execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				SELECT tenant_id,account_id,$2,kind,credential_revision,now()
				FROM cmp_cloud_accounts CROSS JOIN (VALUES ('network'),('subnet'),('security-group'),('elastic-ip')) AS catalog(kind)
				WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.region)
			execFreshness(t, db, `INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation,links)
				SELECT scope_id,CASE kind WHEN 'network' THEN $2 WHEN 'subnet' THEN $3 WHEN 'security-group' THEN $4 ELSE 'eip-policy' END,
				'fixture','available',generation,
				CASE WHEN kind='subnet' OR (kind='security-group' AND $1::text='ali')
					THEN jsonb_build_array(jsonb_build_object('kind','network','id',$2::text,'relation','in_network')) ELSE '[]'::jsonb END
				FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.vpc, tc.subnet, tc.group)

			management := func(kind, id string) string {
				return project + "/assets/network-resources/" + kind + "/" + id + "/management?account=" + tc.account + "&region=" + tc.region
			}
			vpc := management("network", tc.vpc)
			var initial inventory.ManagementMode
			testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", vpc, inventoryViewerToken, "", "", 200), &initial)
			if initial.Mode != "account" || initial.Revision != 0 {
				t.Fatalf("unexpected inherited network mode: %+v", initial)
			}
			revision := strconv.FormatInt(initial.OwnershipRevision, 10)
			mode := func(m string) string { return fmt.Sprintf(`{"mode":%q,"ownership_revision":%q}`, m, revision) }
			scheduleResponse(t, api, "GET", strings.Replace(vpc, "/source/", "/dest/", 1), inventoryAdminToken, "", "", 403)
			scheduleResponse(t, api, "GET", management("volume", tc.vpc), inventoryAdminToken, "", "", 400)
			scheduleResponse(t, api, "PUT", vpc, inventoryViewerToken, `"0"`, mode("external"), 403)
			var output bytes.Buffer
			if err := commands.RunNetworkManagementClient(t.Context(), []string{"network-management-set", "tenant", "source", tc.account, tc.region, "network", tc.vpc, "0"},
				server.URL, inventoryAdminToken, strings.NewReader(mode("external")), &output, server.Client().Transport); err != nil ||
				!strings.Contains(output.String(), `"mode":"external"`) {
				t.Fatalf("set network mode through CLI: %v %s", err, output.String())
			}
			scheduleResponse(t, api, "PUT", vpc, inventoryAdminToken, `"0"`, mode("platform"), 412)
			asset := fmt.Sprintf(`"account":%q,"region":%q`, tc.account, tc.region)
			subnet := fmt.Sprintf(`{%s,"kind":"subnet","parent_id":%q,"name":"managed-subnet","cidr":"10.20.1.0/24","zone":%q}`,
				asset, tc.vpc, tc.region+"-a")
			deleteSubnet := fmt.Sprintf(`{%s,"kind":"subnet","asset_id":%q}`, asset, tc.subnet)
			requestPowerOperation(t, api, operationsPath+"/delete", "delete-vpc-"+tc.account, revision,
				fmt.Sprintf(`{%s,"kind":"network","asset_id":%q}`, asset, tc.vpc), 409)
			requestPowerOperation(t, api, operationsPath, "create-subnet-"+tc.account, revision, subnet, 409)
			if tc.account == "ali" {
				requestPowerOperation(t, api, operationsPath, "create-managed-group", revision,
					fmt.Sprintf(`{%s,"kind":"security-group","parent_id":%q,"name":"managed-group"}`, asset, tc.vpc), 409)
			}
			requestPowerOperation(t, api, operationsPath+"/delete", "parent-delete-"+tc.account, revision, deleteSubnet, 409)
			scheduleResponse(t, api, "PUT", vpc, inventoryAdminToken, `"1"`, mode("platform"), 200)
			scheduleResponse(t, api, "PUT", management("subnet", tc.subnet), inventoryAdminToken, `"0"`, mode("observe"), 200)
			requestPowerOperation(t, api, operationsPath+"/delete", "direct-delete-"+tc.account, revision, deleteSubnet, 409)
			scheduleResponse(t, api, "PUT", management("security-group", tc.group), inventoryAdminToken, `"0"`, mode("external"), 200)
			rule := fixtureSecurityRule("10.20.1.0/24")
			payload, err := json.Marshal(operations.NetworkInput{Account: tc.account, Region: tc.region, Kind: provider.SecurityGroupRule,
				NetworkSpec: provider.NetworkSpec{ParentID: tc.group, Rule: &rule}})
			if err != nil {
				t.Fatal(err)
			}
			requestPowerOperation(t, api, operationsPath, "new-rule-"+tc.account, revision, string(payload), 409)
			requestPowerOperation(t, api, operationsPath+"/revoke-rule", "revoke-rule-"+tc.account, revision,
				fmt.Sprintf(`{%s,"parent_id":%q,"rule_id":"rule-policy"}`, asset, tc.group), 409)
			requestPowerOperation(t, api, operationsPath+"/delete", "delete-group-"+tc.account, revision,
				fmt.Sprintf(`{%s,"kind":"security-group","asset_id":%q,"confirm_rule_removal":true}`, asset, tc.group), 409)
			scheduleResponse(t, api, "PUT", management("elastic-ip", "eip-policy"), inventoryAdminToken, `"0"`, mode("external"), 200)
			for _, action := range []string{"release", "bind", "unbind"} {
				extra := ""
				if action != "release" {
					extra = `,"instance_id":"instance-policy","instance_revision":` + revision
				}
				requestPowerOperation(t, api, operationsPath+"/"+action+"-elastic-ip", action+"-"+tc.account, revision,
					fmt.Sprintf(`{%s,"asset_id":"eip-policy","public_address":"203.0.113.10"%s}`, asset, extra), 409)
			}
			admitted := requestPowerOperation(t, api, operationsPath, "platform-subnet-"+tc.account, revision, subnet, 202)
			scheduleResponse(t, api, "PUT", vpc, inventoryAdminToken, `"2"`, mode("external"), 409)
			expectedAudit := 5
			if tc.account == "tc" {
				var operation operations.Operation
				testsupport.DecodeProjectData(t, admitted, &operation)
				execFreshness(t, db, `UPDATE cmp_asset_management_modes SET mode='external' WHERE scope_id=(
					SELECT parent_scope_id FROM cmp_network_intents WHERE operation_id=$1)`, operation.ID)
				assertManagedDispatchBlocked(t, db, operation.ID)
				scheduleResponse(t, api, "PUT", vpc, inventoryAdminToken, `"2"`, mode("platform"), 200)
				scheduleResponse(t, api, "PUT", management("subnet", tc.subnet), inventoryAdminToken, `"1"`, mode("platform"), 200)
				requestPowerOperation(t, api, operationsPath+"/delete", "platform-delete-subnet", revision, deleteSubnet, 202)
				scheduleResponse(t, api, "PUT", vpc, inventoryAdminToken, `"3"`, mode("observe"), 409)
				expectedAudit += 2
			}
			var count int
			err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE account_id=$1 AND action='set-network-management'`, tc.account).Scan(&count)
			if err != nil || count != expectedAudit {
				t.Fatalf("unexpected network management audit: %d %v", count, err)
			}
		})
	}
}
