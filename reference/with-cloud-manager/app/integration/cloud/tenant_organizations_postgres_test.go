package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
)

const tenantOrganizationPath = "/v1/tenants/lab/organizations"

func TestAcceptanceTenantOrganizationsUpgrade(t *testing.T) {
	db := dbtest.Open(t)
	if err := identity.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	execFreshness(t, db, `INSERT INTO cmp_tenants VALUES ('lab');
		INSERT INTO cmp_projects (tenant_id,project_id) VALUES ('lab','previous');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
		('lab','tenant-automation','service','fixture','old-automation'),
		('lab','browser','human','https://issuer.example.test','old-admin');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('lab','previous','browser','admin');
		INSERT INTO cmp_tenant_administrators(tenant_id,principal_id,active) VALUES ('lab','tenant-automation',true);
		INSERT INTO cmp_tenant_administration_events(tenant_id,action,subject_id,principal_id,actor_id,revision)
		VALUES ('lab','create-project','previous','browser','tenant-automation',1)`)
	if err := cloudmanager.MigrateCloudManager(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(tenantAutomationToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','tenant-automation',now()+interval '10 minutes')`, digest[:])
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	checkOrganizationRevision(t, organizationRequest(t, app, "GET", tenantProjectPath+"/previous/organization", "", "", 200), `"0"`)
	var receipt identity.TenantProjectReceipt
	replay := organizationRequest(t, app, "POST", tenantProjectPath, "", `{"id":"previous","initial_admin":"browser"}`, 201)
	testsupport.DecodeProjectData(t, replay, &receipt)
	if receipt.Created || receipt.Organization != "" {
		t.Fatalf("legacy creation did not replay: %+v", receipt)
	}
}

func TestAcceptanceTenantOrganizations(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('lab','tenant-automation','service','fixture','org-management');
		INSERT INTO cmp_tenant_organizations (tenant_id,organization_id,name,active)
		VALUES ('foreign','foreign-unit','Foreign',true)`)
	digest := sha256.Sum256([]byte(tenantAutomationToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','tenant-automation',now()+interval '10 minutes')`, digest[:])
	if _, err := identity.NewIdentityInstaller(db).SetTenantAdmin(t.Context(), "lab", "tenant-automation", 0, true); err != nil {
		t.Fatal(err)
	}
	scheduleResponse(t, handler, "GET", tenantOrganizationPath, freshnessToken, "", "", 403)
	organizationRequest(t, handler, "GET", "/v1/tenants/foreign/organizations", "", "", 403)
	organizationRequest(t, handler, "GET", tenantOrganizationPath+"/foreign-unit", "", "", 404)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/other-parent", `"0"`,
		`{"name":"Invalid","parent":"foreign-unit","active":true}`, 404)

	verifyOrganizationDirectory(t, handler)
	verifyProjectAssignments(t, db, handler)
	verifyOrganizationArchival(t, handler)
	verifyOrganizationConcurrentMoves(t, handler)
	verifyOrganizationAudit(t, handler)
	verifyOrganizationBrowser(t, db, handler)
	verifyOrganizationOpenAPI(t, handler)
}

func verifyOrganizationDirectory(t *testing.T, handler http.Handler) {
	t.Helper()
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", "", `{"name":"Department","active":true}`, 412)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"0"`, `{"name":"Department","active":null}`, 400)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"0"`, `{"name":"Department","active":true,"active":false}`, 400)
	dept := `{"name":"Engineering Department","active":true}`
	checkOrganizationRevision(t, organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"0"`, dept, 200), `"1"`)
	checkOrganizationRevision(t, organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"1"`, dept, 200), `"1"`)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"0"`, dept, 412)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/team", `"0"`, `{"name":"Team","parent":"dept","active":true}`, 200)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"1"`, `{"name":"Department","parent":"team","active":true}`, 409)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"1"`, `{"name":"Department","parent":"dept","active":true}`, 409)

	var first, next identity.TenantOrganizationPage
	testsupport.DecodeProjectData(t, organizationRequest(t, handler, "GET", tenantOrganizationPath+"?limit=1", "", "", 200), &first)
	testsupport.DecodeProjectData(t, organizationRequest(t, handler, "GET", tenantOrganizationPath+"?limit=1&after="+first.Next, "", "", 200), &next)
	if len(first.Items) != 1 || first.Items[0].Name != "Engineering Department" || first.Next != "dept" || len(next.Items) != 1 ||
		next.Items[0].Parent != "dept" || next.Items[0].ID != "team" || next.Next != "" {
		t.Fatalf("unexpected directory pages: %+v / %+v", first, next)
	}
}

func verifyProjectAssignments(t *testing.T, db *sql.DB, handler http.Handler) {
	t.Helper()
	const legacy = tenantProjectPath + "/compute/organization"
	checkOrganizationRevision(t, organizationRequest(t, handler, "GET", legacy, "", "", 200), `"0"`)
	organizationRequest(t, handler, "PUT", legacy, `"0"`, `{"organization":"foreign-unit"}`, 404)
	organizationRequest(t, handler, "PUT", legacy, `"0"`, `{}`, 400)
	checkOrganizationRevision(t, organizationRequest(t, handler, "PUT", legacy, `"0"`, `{"organization":"team"}`, 200), `"1"`)
	organizationRequest(t, handler, "PUT", legacy, `"0"`, `{"organization":""}`, 412)
	organizationRequest(t, handler, "GET", tenantProjectPath+"/compute/assets", "", "", 403)

	const input = `{"id":"assigned","initial_admin":"browser","organization":"dept"}`
	organizationRequest(t, handler, "POST", tenantProjectPath, "", input, 201)
	checkOrganizationRevision(t, organizationRequest(t, handler, "GET", tenantProjectPath+"/assigned/organization", "", "", 200), `"1"`)
	organizationRequest(t, handler, "POST", tenantProjectPath, "", `{"id":"assigned","initial_admin":"browser","organization":"team"}`, 409)
	organizationRequest(t, handler, "POST", tenantProjectPath, "", `{"id":"absent","initial_admin":"browser","organization":"foreign-unit"}`, 404)
	execFreshness(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT reject_assignment_audit
		CHECK (action<>'assign-project-organization') NOT VALID`)
	organizationRequest(t, handler, "PUT", tenantProjectPath+"/assigned/organization", `"1"`, `{"organization":"team"}`, 503)
	var assignment identity.ProjectOrganization
	response := organizationRequest(t, handler, "GET", tenantProjectPath+"/assigned/organization", "", "", 200)
	testsupport.DecodeProjectData(t, response, &assignment)
	if assignment.Organization != "dept" || assignment.Revision != 1 {
		t.Fatalf("failed audit changed the assignment: %+v", assignment)
	}
	execFreshness(t, db, "ALTER TABLE cmp_project_audit DROP CONSTRAINT reject_assignment_audit")

	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	run := func(args []string, input, want string) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunTenantClient(t.Context(), args, server.URL, tenantAutomationToken, strings.NewReader(input), &output, server.Client().Transport)
		if err != nil || !strings.Contains(output.String(), want) {
			t.Fatalf("organization CLI %v: %v %s", args, err, output.String())
		}
	}
	run([]string{"organization-get", "lab", "team"}, "", `"parent":"dept"`)
	run([]string{"organizations", "lab", "--after", "dept"}, "", `"id":"team"`)
	run([]string{"organization-set", "lab", "independent", "0"}, `{"name":"Independent","active":true}`, `"revision":"1"`)
	run([]string{"project-organization-get", "lab", "assigned"}, "", `"organization":"dept"`)
	run([]string{"project-organization-set", "lab", "assigned", "1"}, `{"organization":"independent"}`, `"organization_revision":"2"`)
	run([]string{"project-create", "lab"}, input, `"created":false`)
}

func verifyOrganizationArchival(t *testing.T, handler http.Handler) {
	t.Helper()
	team := `{"name":"Team","parent":"dept","active":false}`
	dept := `{"name":"Engineering Department","active":false}`
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"1"`, dept, 409)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/team", `"1"`, team, 409)
	checkOrganizationRevision(t, organizationRequest(t, handler, "PUT", tenantProjectPath+"/compute/organization", `"1"`,
		`{"organization":""}`, 200), `"2"`)
	checkOrganizationRevision(t, organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/team", `"1"`, team, 200), `"2"`)
	checkOrganizationRevision(t, organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"1"`, dept, 200), `"2"`)
	organizationRequest(t, handler, "PUT", tenantProjectPath+"/compute/organization", `"2"`, `{"organization":"team"}`, 409)
	organizationRequest(t, handler, "POST", tenantProjectPath, "", `{"id":"archived","initial_admin":"browser","organization":"dept"}`, 409)
	const restoreTeam = `{"name":"Team","parent":"dept","active":true}`
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/team", `"2"`, restoreTeam, 409)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/dept", `"2"`, `{"name":"Engineering Department","active":true}`, 200)
	organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/team", `"2"`, restoreTeam, 200)
}

func verifyOrganizationConcurrentMoves(t *testing.T, handler http.Handler) {
	t.Helper()
	for _, id := range []string{"east", "west"} {
		organizationRequest(t, handler, "PUT", tenantOrganizationPath+"/"+id, `"0"`, fmt.Sprintf(`{"name":"%s","active":true}`, id), 200)
	}
	start := make(chan struct{})
	responses := make(chan int, 2)
	for id, parent := range map[string]string{"east": "west", "west": "east"} {
		go func() {
			<-start
			body := fmt.Sprintf(`{"name":"%s","parent":"%s","active":true}`, id, parent)
			req := httptest.NewRequestWithContext(t.Context(), "PUT", tenantOrganizationPath+"/"+id, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+tenantAutomationToken)
			req.Header.Set("If-Match", `"1"`)
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			responses <- res.Code
		}()
	}
	close(start)
	results := map[int]int{}
	results[<-responses]++
	results[<-responses]++
	if results[200] != 1 || results[409] != 1 {
		t.Fatalf("concurrent reparenting statuses: %v", results)
	}
}

func verifyOrganizationAudit(t *testing.T, handler http.Handler) {
	t.Helper()
	var page identity.TenantAdministrationPage
	testsupport.DecodeProjectData(t, organizationRequest(t, handler, "GET", tenantAuditPath, "", "", 200), &page)
	createdDept := 0
	movedAssigned := 0
	for _, event := range page.Items {
		if event.Action == "set-organization" && event.SubjectID == "dept" && event.Revision == 1 {
			createdDept++
			if event.OrganizationName != "Engineering Department" || event.Actor != "tenant-automation" {
				t.Fatalf("missing organization snapshot: %+v", event)
			}
		}
		if event.Action == "assign-project-organization" && event.SubjectID == "assigned" {
			movedAssigned++
			if event.Organization != "independent" || event.Revision != 2 {
				t.Fatalf("unexpected assignment audit: %+v", event)
			}
		}
	}
	if createdDept != 1 || movedAssigned != 1 {
		t.Fatalf("idempotent write or audit rollback left extra events: %+v", page.Items)
	}
}

func verifyOrganizationBrowser(t *testing.T, db *sql.DB, handler http.Handler) {
	t.Helper()
	if _, err := identity.NewIdentityInstaller(db).SetTenantAdmin(t.Context(), "lab", "browser", 0, true); err != nil {
		t.Fatal(err)
	}
	cookie, err := identity.NewBrowserSessions(db).Login(t.Context(), "lab", "https://issuer.example.test", "freshness", "")
	if err != nil {
		t.Fatal(err)
	}
	const path = tenantOrganizationPath + "/from-browser"
	const body = `{"name":"Browser","active":true}`
	for _, test := range []struct {
		csrf   bool
		status int
	}{{false, http.StatusForbidden}, {true, http.StatusOK}} {
		request := newTenantBrowserRequest(t, "PUT", path, cookie, body, test.csrf)
		request.Header.Set("If-Match", `"0"`)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		requireFreshnessStatus(t, response, test.status)
	}
}

func verifyOrganizationOpenAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	spec := freshnessRequest(t, handler, "/openapi.json", "")
	var document openapi.Document
	if err := json.Unmarshal(spec.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/tenants/{tenant}/organizations/{organization}",
		"/v1/tenants/{tenant}/projects/{project}/organization"} {
		item := document.Paths[path]
		if item.Get == nil || item.Put == nil || len(item.Get.Security) != 2 || len(item.Put.Security) != 2 ||
			item.Put.RequestBody == nil || item.Put.Responses["412"].Description == "" {
			t.Fatalf("incomplete organization OpenAPI at %s: %+v", path, item)
		}
		var revision bool
		for _, parameter := range item.Put.Parameters {
			revision = revision || (parameter.Name == "If-Match" && parameter.In == "header" && parameter.Required)
		}
		if !revision {
			t.Fatalf("organization OpenAPI at %s does not require If-Match", path)
		}
	}
}

func checkOrganizationRevision(t *testing.T, response *httptest.ResponseRecorder, expected string) {
	t.Helper()
	if response.Header().Get("ETag") != expected || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected organization response headers: %+v", response.Header())
	}
}

func organizationRequest(t *testing.T, handler http.Handler, method, path, match, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	return scheduleResponse(t, handler, method, path, tenantAutomationToken, match, body, status)
}
