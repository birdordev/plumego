package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/identity"
)

const tenantProjectPath = "/v1/tenants/lab/projects"
const tenantAuditPath = "/v1/tenants/lab/administration/audit"
const tenantAutomationToken = "fixture-tenant-administration-service"

func TestAcceptanceTenantProjectAdministration(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	execFreshness(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
		('lab','tenant-owner','human','https://issuer.example.test','tenant-owner'),
		('lab','tenant-automation','service','fixture','tenant-automation'),
		('foreign','foreign-only','human','https://issuer.example.test','foreign-only');
		UPDATE cmp_memberships SET role='admin' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer')`)
	digest := sha256.Sum256([]byte(tenantAutomationToken))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','tenant-automation',now()+interval '10 minutes')`, digest[:])
	installer := identity.NewIdentityInstaller(db)
	scheduleResponse(t, handler, "GET", tenantProjectPath, freshnessToken, "", "", 403)

	for _, principal := range []string{"tenant-owner", "tenant-automation"} {
		var output bytes.Buffer
		err := commands.RunIdentityInstall(t.Context(), installer, []string{"tenant-admin-set", "lab", principal, "0", "enable"}, nil, &output)
		if err != nil || !strings.Contains(output.String(), `"active":true,"revision":"1"`) {
			t.Fatalf("grant %s: %v %s", principal, err, output.String())
		}
		if _, err := installer.SetTenantAdmin(t.Context(), "lab", principal, 0, false); !errors.Is(err, identity.ErrTenantAdminStale) {
			t.Fatalf("stale grant: %v", err)
		}
	}
	cookie, err := identity.NewBrowserSessions(db).Login(t.Context(), "lab", "https://issuer.example.test", "tenant-owner", "")
	if err != nil {
		t.Fatal(err)
	}
	verifyTenantProjectBrowser(t, db, handler, cookie)
	verifyTenantProjectCLI(t, handler)

	var page identity.TenantAdministrationPage
	testsupport.DecodeProjectData(t, scheduleResponse(t, handler, "GET", tenantAuditPath+"?limit=2", tenantAutomationToken, "", "", 200), &page)
	if len(page.Items) != 2 || page.NextAfter == 0 || page.Items[0].Actor != "" ||
		page.Items[0].Active == nil || !*page.Items[0].Active {
		t.Fatalf("invalid grant audit: %+v", page)
	}
	var later identity.TenantAdministrationPage
	testsupport.DecodeProjectData(t, scheduleResponse(t, handler, "GET", tenantAuditPath+"?after="+strconv.FormatInt(page.NextAfter, 10), tenantAutomationToken, "", "", 200), &later)
	if len(later.Items) != 2 || later.Items[0].Actor != "tenant-owner" || later.Items[1].Actor != "tenant-automation" {
		t.Fatalf("invalid project audit: %+v", later)
	}
	if grant, err := installer.SetTenantAdmin(t.Context(), "lab", "tenant-owner", 1, false); err != nil || grant.Active || grant.Revision != 2 {
		t.Fatalf("disable: %+v %v", grant, err)
	}
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "GET", tenantProjectPath, cookie, "", false), 403)
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "GET", tenantProjectPath+"/browser-created/members", cookie, "", false), 200)
	_, err = identity.NewProjectMembers(db).CreateServiceAccount(t.Context(), freshnessToken, identity.Scope{Tenant: "lab", Project: "compute"},
		identity.ProjectServiceAccountInput{Principal: "project-only", Role: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installer.SetTenantAdmin(t.Context(), "lab", "project-only", 0, true); !errors.Is(err, identity.ErrTenantAdminMissing) {
		t.Fatalf("managed project service account grant: %v", err)
	}
	verifyConcurrentTenantProjectCreation(t, handler)
}

func verifyConcurrentTenantProjectCreation(t *testing.T, handler http.Handler) {
	t.Helper()
	const body = `{"id":"concurrent","initial_admin":"browser"}`
	start := make(chan struct{})
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tenantProjectPath, strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+tenantAutomationToken)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			responses <- response
		}()
	}
	close(start)
	created := 0
	for range 2 {
		response := <-responses
		requireFreshnessStatus(t, response, http.StatusCreated)
		var receipt identity.TenantProjectReceipt
		testsupport.DecodeProjectData(t, response, &receipt)
		if receipt.Created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("concurrent creation committed %d times", created)
	}
}

func verifyTenantProjectBrowser(t *testing.T, db *sql.DB, handler http.Handler, cookie string) {
	t.Helper()
	var profile identity.BrowserProfile
	res := tenantBrowserRequest(t, handler, "GET", "/console/session", cookie, "", false)
	requireFreshnessStatus(t, res, 200)
	testsupport.DecodeProjectData(t, res, &profile)
	if !profile.TenantAdmin || len(profile.Projects) != 0 {
		t.Fatalf("unexpected tenant-only profile: %+v", profile)
	}
	var first, next identity.TenantProjectPage
	res = tenantBrowserRequest(t, handler, "GET", tenantProjectPath+"?limit=1", cookie, "", false)
	requireFreshnessStatus(t, res, 200)
	testsupport.DecodeProjectData(t, res, &first)
	res = tenantBrowserRequest(t, handler, "GET", tenantProjectPath+"?limit=1&after="+first.Next, cookie, "", false)
	requireFreshnessStatus(t, res, 200)
	testsupport.DecodeProjectData(t, res, &next)
	if len(first.Items) != 1 || first.Items[0].ID != "compute" || first.Items[0].Role != "" ||
		first.Next != "compute" || len(next.Items) != 1 || next.Items[0].ID != "denied" {
		t.Fatalf("unexpected tenant directory: %+v / %+v", first, next)
	}
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "GET", tenantProjectPath+"/compute/assets", cookie, "", false), 403)
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "GET", "/v1/tenants/foreign/projects", cookie, "", false), 403)
	const input = `{"id":"browser-created","initial_admin":"tenant-owner"}`
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "POST", tenantProjectPath, cookie, input, false), 403)
	for _, wantCreated := range []bool{true, false} {
		var receipt identity.TenantProjectReceipt
		res = tenantBrowserRequest(t, handler, "POST", tenantProjectPath, cookie, input, true)
		requireFreshnessStatus(t, res, 201)
		testsupport.DecodeProjectData(t, res, &receipt)
		if receipt.ID != "browser-created" || receipt.InitialAdmin != "tenant-owner" || receipt.Created != wantCreated {
			t.Fatalf("unexpected creation receipt: %+v", receipt)
		}
	}
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "GET", tenantProjectPath+"/browser-created/members", cookie, "", false), 200)
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "POST", tenantProjectPath, cookie, `{"id":"browser-created","initial_admin":"browser"}`, true), 409)
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "POST", tenantProjectPath, cookie, `{"id":"compute","initial_admin":"browser"}`, true), 409)
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "POST", tenantProjectPath, cookie, `{"id":"ineligible","initial_admin":"foreign-only"}`, true), 404)
	execFreshness(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT reject_tenant_project_audit
		CHECK (action<>'create-tenant-project') NOT VALID`)
	requireFreshnessStatus(t, tenantBrowserRequest(t, handler, "POST", tenantProjectPath, cookie, `{"id":"rolled-back","initial_admin":"browser"}`, true), 503)
	var remains bool
	err := db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM cmp_projects WHERE (tenant_id,project_id)=('lab','rolled-back')) OR
		EXISTS (SELECT 1 FROM cmp_tenant_administration_events WHERE (tenant_id,subject_id)=('lab','rolled-back'))`).Scan(&remains)
	if err != nil || remains {
		t.Fatalf("project creation did not roll back: %v %v", remains, err)
	}
	execFreshness(t, db, `ALTER TABLE cmp_project_audit DROP CONSTRAINT reject_tenant_project_audit`)
}

func tenantBrowserRequest(t *testing.T, handler http.Handler, method, path, cookie, body string, csrf bool) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, newTenantBrowserRequest(t, method, path, cookie, body, csrf))
	return res
}

func newTenantBrowserRequest(t *testing.T, method, path, cookie, body string, csrf bool) *http.Request {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: cookie})
	req.Header.Set("Origin", "https://freshness.example.test")
	req.Header.Set("Content-Type", "application/json")
	if csrf {
		req.Header.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(cookie))
	}
	return req
}

func verifyTenantProjectCLI(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	run := func(args []string, input, want string) {
		t.Helper()
		var output bytes.Buffer
		err := commands.RunTenantClient(t.Context(), args, server.URL, tenantAutomationToken, strings.NewReader(input), &output, server.Client().Transport)
		if err != nil || !strings.Contains(output.String(), want) {
			t.Fatalf("tenant CLI %v: %v %s", args, err, output.String())
		}
	}
	run([]string{"projects", "lab", "--after", "denied", "--limit", "1"}, "", `"id":"shared"`)
	run([]string{"project-create", "lab"}, `{"id":"cli-created","initial_admin":"browser"}`, `"created":true`)
	run([]string{"audit", "lab", "--limit", "1"}, "", `"action":"set-tenant-administrator"`)
	scheduleResponse(t, handler, "GET", tenantProjectPath+"/cli-created/members", tenantAutomationToken, "", "", 403)
}
