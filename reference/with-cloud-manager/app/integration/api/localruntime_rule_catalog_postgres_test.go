package apitest

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWebsiteAlertRuleCatalog(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := cloudapp.MigrateCloudManagerSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_projects VALUES ('tenant','other');
	INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','other','admin','admin');
	INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','foreign-agent','service','test','foreign-agent');
	INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','other','foreign-agent','viewer');
	INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id) VALUES ('tenant','other','foreign-agent');
	INSERT INTO cmp_local_connectors (tenant_id,project_id,connector_id,agent_id,revoked_at)
	VALUES ('tenant','project','site','agent',NULL),('tenant','other','site','foreign-agent',NULL);
	INSERT INTO cmp_local_website_traffic_sources (tenant_id,project_id,connector_id,site_id,format,revision,cursor,last_seen_at)
	SELECT 'tenant','project','site','site-'||lpad(i::text,2,'0'),'nginx',0,'{}',statement_timestamp()
	FROM generate_series(1,42) i;
	INSERT INTO cmp_local_website_traffic_sources (tenant_id,project_id,connector_id,site_id,format,revision,cursor,last_seen_at)
	VALUES ('tenant','other','site','foreign','caddy',0,'{}',statement_timestamp());`)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, actor, body string, want int, out any) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if actor != "" {
			r.Header.Set("Authorization", "Bearer "+tokens[actor])
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body)
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
	}
	const root = "/v1/tenants/tenant/projects/project"
	const path = root + "/alert-rule-sources/website-traffic"
	request("GET", path, "", "", http.StatusUnauthorized, nil)
	request("GET", path, "viewer", "", http.StatusForbidden, nil)
	request("GET", path+"?connector=site&connector=site", "admin", "", 400, nil)
	request("GET", path+"?connector=other&after=site%2Fsite-01", "admin", "", 400, nil)
	var page struct {
		Items []struct {
			Connector, Site     string
			Configured, Enabled int
		}
		Next string
	}
	request("GET", path+"?connector=site", "admin", "", 200, &page)
	if len(page.Items) != 40 || page.Next != "site/site-40" || page.Items[0].Site != "site-01" {
		t.Fatalf("unexpected first page: %+v", page)
	}
	cursor := page.Next
	page.Next = ""
	request("GET", path+"?connector=site&after="+url.QueryEscape(cursor), "admin", "", 200, &page)
	if len(page.Items) != 2 || page.Items[0].Site != "site-41" || page.Items[1].Site != "site-42" || page.Next != "" {
		t.Fatalf("unexpected next page: %+v", page)
	}
	request("GET", strings.Replace(path, "/project/", "/other/", 1), "admin", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].Site != "foreign" {
		t.Fatalf("project boundary failed: %+v", page)
	}
	rule := root + "/local-connectors/site/website-traffic/site-01/rules/server_error_rate"
	request("PUT", rule, "admin", `{"after":0,"enabled":true,"window_minutes":5,"minimum_requests":1,"threshold_bp":100}`, 200, nil)
	request("GET", path, "admin", "", 200, &page)
	if page.Items[0].Enabled != 1 || page.Items[0].Configured != 1 {
		t.Fatalf("catalog did not reflect saved rule: %+v", page.Items[0])
	}
	exec("UPDATE cmp_local_connectors SET revoked_at=statement_timestamp() WHERE project_id='project'")
	request("GET", path, "admin", "", 200, &page)
	if len(page.Items) != 0 {
		t.Fatal("revoked connector was exposed as editable")
	}
}
