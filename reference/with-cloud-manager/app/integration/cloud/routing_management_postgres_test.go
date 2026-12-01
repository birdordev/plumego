package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

const routingProject = "/v1/tenants/tenant/projects/source"

func TestAcceptanceRoutingManagement(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	const reviewer = "fixture-routing-management-reviewer-token"
	hash := sha256.Sum256([]byte(reviewer))
	execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','routing-reviewer','service','fixture','routing-reviewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','source','routing-reviewer','approver');`)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','routing-reviewer',now()+interval '10 minutes')`, hash[:])
	for _, tc := range []struct{ account, region, lb, product string }{
		{"tc", "ap-guangzhou", "lb-policy", "tencent-clb"},
		{"ali", "cn-hangzhou", "alb-policy", "alibaba-alb"},
		{"hw", "cn-north-4", lbConfigurationHuaweiID, "huawei-elb"},
	} {
		t.Run(tc.account, func(t *testing.T) {
			verifyModeFixture(t, db, tc.account)
			accountInventoryCall(t, api, accountSourcePath+"/"+tc.account, inventoryAdminToken, `{"action":"enable-write"}`, 200)
			execFreshness(t, db, `INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
				SELECT tenant_id,account_id,CASE kind WHEN 'dns-zone' THEN 'global' ELSE $2 END,kind,credential_revision,now()
				FROM cmp_cloud_accounts CROSS JOIN (VALUES ('load-balancer'),('dns-zone')) AS catalog(kind)
				WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.region)
			execFreshness(t, db, `INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,load_balancer)
				SELECT scope_id,CASE kind WHEN 'load-balancer' THEN $2 ELSE 'zone-policy' END,
					CASE kind WHEN 'load-balancer' THEN 'fixture' ELSE 'example.test' END,'available',generation,
					CASE WHEN kind='load-balancer' THEN jsonb_build_object('product',$3::text) END
				FROM cmp_inventory_scopes WHERE (tenant_id,account_id)=('tenant',$1)`, tc.account, tc.lb, tc.product)
			management := func(kind, id, region string) string {
				return routingProject + "/assets/network-resources/" + kind + "/" + id + "/management?account=" + tc.account + "&region=" + region
			}
			lb := management("load-balancer", tc.lb, tc.region)
			dns := management("dns-zone", "zone-policy", "global")
			var initial inventory.ManagementMode
			testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", lb, inventoryViewerToken, "", "", 200), &initial)
			revision := strconv.FormatInt(initial.OwnershipRevision, 10)
			mode := func(m string) string { return fmt.Sprintf(`{"mode":%q,"ownership_revision":%q}`, m, revision) }
			scheduleResponse(t, api, "GET", management("dns-zone", "zone-policy", tc.region), inventoryAdminToken, "", "", 400)
			scheduleResponse(t, api, "GET", strings.Replace(dns, "/source/", "/dest/", 1), inventoryAdminToken, "", "", 403)
			scheduleResponse(t, api, "PUT", lb, inventoryViewerToken, `"0"`, mode("external"), 403)
			scheduleResponse(t, api, "PUT", lb, inventoryAdminToken, `"0"`, mode("external"), 200)
			var out bytes.Buffer
			if err := commands.RunNetworkManagementClient(t.Context(), []string{"network-management-set", "tenant", "source", tc.account, "global", "dns-zone", "zone-policy", "0"},
				server.URL, inventoryAdminToken, strings.NewReader(mode("observe")), &out, server.Client().Transport); err != nil ||
				!strings.Contains(out.String(), `"mode":"observe"`) {
				t.Fatalf("set DNS management through CLI: %v %s", err, out.String())
			}
			scheduleResponse(t, api, "PUT", dns, inventoryAdminToken, `"0"`, mode("platform"), 412)
			rename := verifyRoutingWritesBlocked(t, api, tc.account, tc.region, tc.lb, revision)
			approveManagementChange(t, api, lb, `"1"`, mode("platform"))
			response := requestPowerOperation(t, api, routingProject+"/load-balancers/rename", "platform-"+tc.account, revision, rename, 202)
			scheduleResponse(t, api, "PUT", lb, inventoryAdminToken, `"2"`, mode("observe"), 409)
			if tc.account == "tc" {
				var op operations.Operation
				testsupport.DecodeProjectData(t, response, &op)
				setMode := func(m string) {
					dbtest.LegacyManagementMutation(t, db, "cmp_asset_management_modes", `UPDATE cmp_asset_management_modes SET mode=$2 WHERE (scope_id,external_id)=(
						SELECT scope_id,external_id FROM cmp_instance_operations WHERE operation_id=$1)`, op.ID, m)
				}
				scope := identity.Scope{Tenant: "tenant", Project: "source"}
				store := operations.NewStore(db)
				approve := operations.Approval{Decision: "approve"}
				setMode("external")
				if _, err := store.Approve(t.Context(), reviewer, scope, op.ID, approve); !errors.Is(err, operations.ErrConflict) {
					t.Fatalf("old load balancer request bypassed approval protection: %v", err)
				}
				setMode("platform")
				if _, err := store.Approve(t.Context(), reviewer, scope, op.ID, approve); err != nil {
					t.Fatal(err)
				}
				setMode("observe")
				assertManagedDispatchBlocked(t, db, op.ID)
			}
			var audited int
			err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit
				WHERE account_id=$1 AND action='set-network-management' AND resource_kind IN ('load-balancer','dns-zone')`, tc.account).Scan(&audited)
			if err != nil || audited != 3 {
				t.Fatalf("unexpected routing management audit: %d %v", audited, err)
			}
		})
	}
}

func verifyRoutingWritesBlocked(t *testing.T, api http.Handler, account, region, lb, revision string) string {
	t.Helper()
	base := fmt.Sprintf(`"account":%q,"region":%q,"asset_id":%q`, account, region, lb)
	rename := base + `,"current_name":"fixture","name":"platform-balanced"`
	member := base + `,"target_group_id":"group-policy","member_key":"0123456789abcdef0123456789abcdef"`
	for _, op := range []struct{ path, body string }{
		{"rename", rename},
		{"rename-listener", rename + `,"listener_id":"listener-policy"`},
		{"rename-target-group", rename + `,"target_group_id":"group-policy"`},
		{"backend-weight", member + `,"current_weight":1,"weight":0`},
		{"detach-backend", member + `,"confirm_detach":true`},
		{"attach-backend", base + `,"target_group_id":"group-policy","instance_id":"instance-policy","instance_revision":1,"port":443`},
	} {
		requestPowerOperation(t, api, routingProject+"/load-balancers/"+op.path, op.path+"-"+account, revision, "{"+op.body+"}", 409)
	}
	zone := fmt.Sprintf(`"account":%q,"asset_id":"zone-policy","observed_at":"2026-01-01T00:00:00Z"`, account)
	record := zone + `,"record_id":"record-policy"`
	for _, op := range []struct{ path, body string }{
		{"records", zone + `,"name":"www.example.test","type":"A","value":"203.0.113.10","ttl":300`},
		{"record-update", record + `,"values":["203.0.113.10"],"ttl":300`},
		{"record-status", record + `,"enabled":false`},
		{"record-deletion", record},
	} {
		requestPowerOperation(t, api, routingProject+"/dns-zones/"+op.path, op.path+"-"+account, revision, "{"+op.body+"}", 409)
	}
	return "{" + rename + "}"
}
