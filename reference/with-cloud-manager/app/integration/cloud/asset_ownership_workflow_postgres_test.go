package cloudtest

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceAssetOwnershipWorkflow(t *testing.T) {
	db, api := setupBillingSummary(t)
	execBillingSummary(t, db, `INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant','tc','ap-guangzhou','instance',1,now()),('tenant','blank','ap-guangzhou','instance',1,now()),
		       ('outside','tc','ap-guangzhou','instance',1,now());
		INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
		SELECT s.scope_id, row.id, row.name, 'RUNNING', 1
		FROM (VALUES ('tenant','tc','confirm-me','fixture pending A'),('tenant','tc','transfer-me','fixture pending B'),
		             ('tenant','blank','plain','fixture inherited'),('outside','tc','remote-private','fixture foreign')) AS row(tenant_id, account_id, id, name)
		JOIN cmp_inventory_scopes AS s USING (tenant_id,account_id);
		INSERT INTO cmp_asset_tag_assignments(tenant_id,scope_id,external_id,state,revision)
		SELECT s.tenant_id,s.scope_id,o.external_id,'conflict',2 FROM cmp_inventory_scopes s JOIN cmp_inventory_objects o USING (scope_id)
		WHERE s.account_id='tc';`)
	const source = projectBudgetRoot + "/assets"
	const target = "/v1/tenants/tenant/projects/shared/assets"
	const pending = "?kind=instance&q=fixture&ownership=pending"
	get := func(path string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return scheduleResponse(t, api, http.MethodGet, path, summaryAdmin, "", "", status)
	}
	assertMatches := func(path, present string, absent ...string) {
		t.Helper()
		body := get(path, 200).Body.String()
		if !strings.Contains(body, present) {
			t.Fatalf("%s missing %q: %s", path, present, body)
		}
		for _, value := range absent {
			if strings.Contains(body, value) {
				t.Fatalf("%s leaked %q: %s", path, value, body)
			}
		}
	}
	for _, endpoint := range []string{"", "/changes", "/topology", "/export", "/export-large"} {
		assertMatches(source+endpoint+pending, "confirm-me", "fixture inherited", "remote-private")
	}
	get(source+"?ownership=unknown", 400)
	get(source+"?ownership=pending&ownership=manual", 400)
	get("/v1/tenants/outside/projects/finance/assets"+pending, 403)
	var first inventory.Assets
	testsupport.DecodeProjectData(t, get(source+pending+"&limit=1", 200), &first)
	if len(first.Items) != 1 || first.Next == "" || first.Items[0].OwnershipSource != "pending" {
		t.Fatalf("missing pending page and cursor: %+v", first)
	}
	assertMatches(source+pending+"&cursor="+url.QueryEscape(first.Next), "transfer-me", "confirm-me")
	get(source+"?kind=instance&q=fixture&ownership=account&cursor="+url.QueryEscape(first.Next), 400)

	const confirm = `{"account":"tc","region":"ap-guangzhou","kind":"instance","asset_id":"confirm-me","target_project":"finance"}`
	const transfer = `{"account":"tc","region":"ap-guangzhou","kind":"instance","asset_id":"transfer-me","target_project":"shared"}`
	patch := func(token, match, body string, status int) {
		t.Helper()
		scheduleResponse(t, api, http.MethodPatch, source+"/ownership", token, match, body, status)
	}
	patch(summaryViewer, `"3"`, confirm, 403)
	patch(summaryAdmin, `"2"`, confirm, 412)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"assign-ownership", "tenant", "finance", "confirm-me", "--account", "tc", "--region", "ap-guangzhou",
		"--kind", "instance", "--target-project", "finance", "--revision", "3"}
	if err := commands.RunAssetsClient(t.Context(), args, server.URL, summaryAdmin, &output, server.Client().Transport); err != nil || !strings.Contains(output.String(), `"revision":4`) {
		t.Fatalf("CLI did not resolve pending asset: %s %v", &output, err)
	}
	patch(summaryAdmin, `"3"`, confirm, 412)
	patch(summaryAdmin, `"4"`, confirm, 400)
	assertMatches(source+pending, "transfer-me", "confirm-me")
	assertMatches(source+"?ownership=manual", "confirm-me", "transfer-me")
	execBillingSummary(t, db, `UPDATE cmp_memberships SET role='operator' WHERE (tenant_id,project_id,principal_id)=('tenant','shared','admin')`)
	patch(summaryAdmin, `"3"`, transfer, 403)
	assertMatches(source+pending, "transfer-me", "confirm-me")
	execBillingSummary(t, db, `UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('tenant','shared','admin')`)
	patch(summaryAdmin, `"3"`, transfer, 200)
	assertMatches(target+"?ownership=manual", "transfer-me", "confirm-me")
	output.Reset()
	if err := commands.RunAssetsClient(t.Context(), []string{"list", "tenant", "finance", "--ownership", "manual"}, server.URL, summaryAdmin, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), "confirm-me") || strings.Contains(output.String(), "transfer-me") {
		t.Fatalf("CLI list lost the ownership filter: %s %v", &output, err)
	}
	var changes int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_project_audit WHERE tenant_id='tenant' AND category='ownership'
		AND (action,subject_id) IN (('assign','confirm-me'),('transfer','transfer-me'))`).Scan(&changes); err != nil || changes != 3 {
		t.Fatalf("expected confirmation and both sides of transfer in audit: %d %v", changes, err)
	}
}
