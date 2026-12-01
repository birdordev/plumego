package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptancePendingManagementTakeoverQueue(t *testing.T) {
	db, api, _ := setupAccountInventory(t)
	seedManagementReviewer(t, db)
	verifyModeFixture(t, db, "tc")
	accountInventoryCall(t, api, accountSourcePath+"/tc", inventoryAdminToken, `{"action":"enable-write"}`, 200)
	const otherAdmin = "fixture-takeover-inbox-other-admin-token"
	hash := sha256.Sum256([]byte(otherAdmin))
	execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','second-admin','service','fixture','second-admin');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','source','second-admin','admin');
		INSERT INTO cmp_inventory_scopes(tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,'ap-guangzhou',kind,credential_revision,now() FROM cmp_cloud_accounts
		CROSS JOIN (VALUES ('cache-instance'),('snapshot'),('volume'),('instance')) AS kinds(kind)
		WHERE (tenant_id,account_id)=('tenant','tc');
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation,links)
		SELECT s.scope_id,v.id,v.id,'available',generation,CASE WHEN s.kind='snapshot' THEN
			'[{"kind":"volume","relation":"snapshot_of","id":"disk-takeover"}]'::jsonb ELSE '[]'::jsonb END
		FROM cmp_inventory_scopes AS s JOIN (VALUES ('cache-instance','cache-a'),('cache-instance','cache-b'),
			('cache-instance','cache-expired'),('cache-instance','cache-rejected'),('snapshot','snap-takeover'),
			('volume','disk-takeover'),('instance','ins-takeover')) AS v(kind,id) USING(kind)
		WHERE (s.tenant_id,s.account_id)=('tenant','tc');`)
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','second-admin',now()+interval '10 minutes')`, hash[:])
	const project = "/v1/tenants/tenant/projects/source"
	const queue = project + "/management-takeovers"
	const targetQuery = "?account=tc&region=ap-guangzhou"
	request := func(resource, token string) (string, string) {
		t.Helper()
		mode := project + "/assets/" + resource + targetQuery
		var settings struct {
			OwnershipRevision int64 `json:"ownership_revision,string"`
		}
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", mode, token, "", "", 200), &settings)
		input := func(value string) string {
			return fmt.Sprintf(`{"mode":%q,"ownership_revision":"%d"}`, value, settings.OwnershipRevision)
		}
		scheduleResponse(t, api, "PUT", mode, token, `"0"`, input("external"), 200)
		path := managementTakeoverPath(mode)
		var pending inventory.ManagementTakeover
		testsupport.DecodeProjectData(t, scheduleResponse(t, api, "POST", path, token, `"1"`, input("platform"), 202), &pending)
		return pending.ID, path
	}
	first, firstPath := request("cache-instance/cache-a/management", inventoryAdminToken)
	second, _ := request("cache-instance/cache-b/management", otherAdmin)
	expired, _ := request("cache-instance/cache-expired/management", inventoryAdminToken)
	snapshot, _ := request("snapshot/snap-takeover/management", inventoryAdminToken)
	instance, _ := request("instances/ins-takeover/power-management", inventoryAdminToken)
	execFreshness(t, db, `UPDATE cmp_asset_management_takeovers SET expires_at=statement_timestamp()+interval '10 minutes'
		WHERE request_id IN ($1,$2)`, first, second)
	execFreshness(t, db, `UPDATE cmp_asset_management_takeovers SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day'
		WHERE request_id=$1`, expired)
	read := func(query, token string) inventory.PendingTakeoverPage {
		t.Helper()
		response := scheduleResponse(t, api, "GET", queue+query, token, "", "", 200)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("takeover queue response is cacheable")
		}
		var page inventory.PendingTakeoverPage
		testsupport.DecodeProjectData(t, response, &page)
		return page
	}
	scheduleResponse(t, api, "GET", queue, "", "", "", 401)
	scheduleResponse(t, api, "GET", queue, inventoryViewerToken, "", "", 403)
	scheduleResponse(t, api, "GET", strings.Replace(queue, "/tenant/", "/foreign/", 1), managementReviewerToken, "", "", 403)
	scheduleResponse(t, api, "GET", strings.Replace(queue, "/source/", "/dest/", 1), managementReviewerToken, "", "", 403)
	for _, query := range []string{"?limit=0", "?limit=201", "?region=a&region=b", "?q=search", "?kind=bare-metal", "?cursor=%%%"} {
		scheduleResponse(t, api, "GET", queue+query, managementReviewerToken, "", "", 400)
	}
	const cacheQuery = "?kind=cache-instance&limit=1"
	want := []string{first, second}
	slices.Sort(want)
	page := read(cacheQuery, managementReviewerToken)
	if len(page.Items) != 1 || page.Items[0].ID != want[0] || page.Next == "" {
		t.Fatalf("unexpected first page: %+v", page)
	}
	continuation := "&cursor=" + url.QueryEscape(page.Next)
	page = read(cacheQuery+continuation, managementReviewerToken)
	if len(page.Items) != 1 || page.Items[0].ID != want[1] || page.Next != "" {
		t.Fatalf("unexpected second page: %+v", page)
	}
	scheduleResponse(t, api, "GET", queue+cacheQuery+continuation, managementReviewerToken+"-peer", "", "", 400)
	scheduleResponse(t, api, "GET", queue+"?kind=snapshot&limit=1"+continuation, managementReviewerToken, "", "", 400)
	if own := read("?kind=cache-instance", inventoryAdminToken); len(own.Items) != 1 || own.Items[0].ID != first || own.Items[0].Requester != "admin" {
		t.Fatalf("admin queue contains unexpected records: %+v", own)
	}
	if child := read("?account=tc&region=ap-guangzhou&kind=snapshot", managementReviewerToken); len(child.Items) != 1 || child.Items[0].ID != snapshot {
		t.Fatalf("snapshot request was not resolved through its source disk: %+v", child)
	}
	if vm := read("?kind=instance", managementReviewerToken); len(vm.Items) != 1 || vm.Items[0].ID != instance || vm.Items[0].Coverage != "power" {
		t.Fatalf("instance coverage was lost: %+v", vm)
	}
	var active inventory.TakeoverRecord
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "GET", queue+"/"+snapshot, managementReviewerToken, "", "", 200), &active)
	if active.Status != "pending" || active.Name != "snap-takeover" {
		t.Fatalf("unexpected pending takeover details: %+v", active)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	if err := commands.RunManagementTakeoverClient(t.Context(), []string{"takeover-list", "tenant", "source", "--account", "tc", "--kind", "cache-instance"},
		server.URL, managementReviewerToken, nil, &output, server.Client().Transport); err != nil || !strings.Contains(output.String(), second) {
		t.Fatalf("CLI could not list pending takeovers: %v %s", err, output.String())
	}
	scheduleResponse(t, api, "PATCH", firstPath, managementReviewerToken, "", fmt.Sprintf(`{"id":%q,"decision":"approve"}`, first), 200)
	execFreshness(t, db, `INSERT INTO cmp_asset_ownership(tenant_id,scope_id,external_id,project_id,revision)
		SELECT tenant_id,scope_id,'disk-takeover','dest',20 FROM cmp_inventory_scopes WHERE (tenant_id,account_id,kind)=('tenant','tc','volume');
		UPDATE cmp_memberships SET revision=revision+1 WHERE (tenant_id,project_id,principal_id)=('tenant','source','second-admin');
		UPDATE cmp_instance_power_management SET revision=revision+1 WHERE external_id='ins-takeover';`)
	if remaining := read("", managementReviewerToken); len(remaining.Items) != 0 || remaining.Items == nil || remaining.Next != "" {
		t.Fatalf("expired, stale or decided takeovers remained in the queue: %+v", remaining)
	}
	rejected, rejectPath := request("cache-instance/cache-rejected/management", inventoryAdminToken)
	scheduleResponse(t, api, "PATCH", rejectPath, managementReviewerToken, "", fmt.Sprintf(`{"id":%q,"decision":"reject"}`, rejected), 200)
	verifyTakeoverHistory(t, db, api, queue, map[string]string{first: "approved", second: "stale", expired: "expired",
		snapshot: "stale", instance: "stale", rejected: "rejected"}, first, second, snapshot, rejected)
}
