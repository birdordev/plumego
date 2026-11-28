package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/identity"
)

func TestAcceptanceProjectMemberManagement(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	const project = "/v1/tenants/lab/projects/compute"
	const members = project + "/members"
	const admin = "fixture-project-member-service-admin"
	const worker = "fixture-project-member-service-worker"
	const viewer = `{"role":"viewer","active":true}`
	const inactiveViewer = `{"role":"viewer","active":false}`
	execFreshness(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject,active) VALUES
		('lab','admin-browser','human','https://issuer.example.test','members-admin',true),
		('lab','admin-service','service','fixture','members-admin',true),
		('lab','worker','service','fixture','members-worker',true),
		('lab','inactive','human','https://issuer.example.test','inactive',false),
		('foreign','foreign-only','human','https://issuer.example.test','foreign-only',true);
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
		('lab','compute','admin-browser','admin'),('lab','compute','admin-service','admin');`)
	for principal, token := range map[string]string{"admin-service": admin, "worker": worker} {
		digest := sha256.Sum256([]byte(token))
		execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'lab',$2,now()+interval '10 minutes')`, digest[:], principal)
	}
	browser := func(subject string) string {
		t.Helper()
		credential, err := identity.NewBrowserSessions(db).Login(t.Context(), "lab", "https://issuer.example.test", subject, "")
		if err != nil {
			t.Fatal(err)
		}
		return credential
	}
	browserAdmin, browserViewer := browser("members-admin"), browser("freshness")
	sendBrowser := func(method, path, credential, match, body string, csrf bool) *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		request.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: credential})
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("If-Match", match)
		request.Header.Set("Origin", "https://freshness.example.test")
		if csrf {
			request.Header.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(credential))
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	service := func(method, path, token, match, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return scheduleResponse(t, handler, method, path, token, match, body, status)
	}
	get := func(path string) identity.ProjectMemberPage {
		t.Helper()
		var page identity.ProjectMemberPage
		testsupport.DecodeProjectData(t, service(http.MethodGet, path, admin, "", "", 200), &page)
		return page
	}
	first := get(members + "?limit=1")
	second := get(members + "?limit=1&after=" + first.Next)
	if len(first.Items) != 1 || first.Items[0].Principal != "admin-browser" || first.Next != "admin-browser" ||
		len(second.Items) != 1 || second.Items[0].Principal != "admin-service" {
		t.Fatalf("invalid project member pagination: %+v / %+v", first, second)
	}
	service("GET", members+"?limit=0", admin, "", "", 400)
	service("GET", members+"?limit=10&limit=20", admin, "", "", 400)
	service("GET", members, "", "", "", 401)
	service("GET", members, freshnessToken, "", "", 403)
	service("GET", "/v1/tenants/lab/projects/shared/members", admin, "", "", 403)
	service("GET", "/v1/tenants/foreign/projects/compute/members", admin, "", "", 403)
	service("PUT", members+"/foreign-only", admin, `"0"`, viewer, 404)
	service("PUT", members+"/inactive", admin, `"0"`, viewer, 409)
	service("PUT", members+"/worker", admin, "", viewer, 412)
	service("PUT", members+"/worker", admin, `"0"`, `{"role":"viewer","active":null}`, 400)
	service("PUT", members+"/worker", admin, `"0"`, `{"role":"operator","role":"viewer","active":true}`, 400)
	service("PUT", members+"/worker", freshnessToken, `"0"`, viewer, 403)
	service("GET", project+"/assets", worker, "", "", 403)

	granted := sendBrowser("PUT", members+"/worker", browserAdmin, `"0"`, viewer, false)
	requireFreshnessStatus(t, granted, 403)
	granted = sendBrowser("PUT", members+"/worker", browserAdmin, `"0"`, viewer, true)
	requireFreshnessStatus(t, granted, 200)
	if granted.Header().Get("ETag") != `"1"` || granted.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid member headers: %v", granted.Header())
	}
	service("GET", project+"/assets", worker, "", "", 200)
	service("PUT", members+"/worker", admin, `"0"`, viewer, 412)

	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var cli bytes.Buffer
	run := func(args []string, input string, expected string) {
		t.Helper()
		cli.Reset()
		err := commands.RunGovernanceClient(t.Context(), args, server.URL, admin, strings.NewReader(input), &cli, server.Client().Transport)
		if err != nil || !strings.Contains(cli.String(), expected) {
			t.Fatalf("CLI %v: %v %s", args, err, cli.String())
		}
	}
	run([]string{"members", "lab", "compute", "--after", "viewer", "--limit", "1"}, "", `"principal":"worker"`)
	run([]string{"member-get", "lab", "compute", "worker"}, "", `"revision":"1"`)
	run([]string{"member-set", "lab", "compute", "worker", "1"}, viewer, `"revision":"1"`)
	run([]string{"member-set", "lab", "compute", "worker", "1"}, `{"role":"operator","active":true}`, `"revision":"2"`)
	service("PUT", members+"/worker", admin, `"2"`, `{"role":"operator","active":false}`, 200)
	service("GET", project+"/assets", worker, "", "", 403)
	requireFreshnessStatus(t, sendBrowser("GET", project+"/assets", browserViewer, "", "", false), 200)
	service("PUT", members+"/browser", admin, `"1"`, inactiveViewer, 200)
	requireFreshnessStatus(t, sendBrowser("GET", project+"/assets", browserViewer, "", "", false), 403)

	execFreshness(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT reject_member_audit CHECK (category<>'project_access') NOT VALID`)
	service("PUT", members+"/browser", admin, `"2"`, viewer, 503)
	var member identity.ProjectMember
	testsupport.DecodeProjectData(t, service("GET", members+"/browser", admin, "", "", 200), &member)
	if member.Active || member.Revision != 2 {
		t.Fatalf("audit failure did not roll back membership: %+v", member)
	}
	execFreshness(t, db, "ALTER TABLE cmp_project_audit DROP CONSTRAINT reject_member_audit")
	var history audit.Page
	testsupport.DecodeProjectData(t, service("GET", project+"/audit?category=project_access", admin, "", "", 200), &history)
	if len(history.Items) != 4 || history.Items[0].SubjectID != "browser" || history.Items[0].Actor != "admin-service" ||
		history.Items[3].SubjectID != "worker" || history.Items[3].Actor != "admin-browser" {
		t.Fatalf("unexpected project membership audit: %+v", history.Items)
	}

	const inactiveAdmin = `{"role":"admin","active":false}`
	start, results := make(chan struct{}), make(chan int, 2)
	go func() {
		<-start
		results <- sendBrowser("PUT", members+"/admin-service", browserAdmin, `"1"`, inactiveAdmin, true).Code
	}()
	go func() {
		<-start
		req := httptest.NewRequestWithContext(t.Context(), "PUT", members+"/admin-browser", strings.NewReader(inactiveAdmin))
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1"`)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		results <- res.Code
	}()
	close(start)
	counts := map[int]int{}
	counts[<-results]++
	counts[<-results]++
	if counts[http.StatusOK] != 1 || counts[http.StatusForbidden] != 1 {
		t.Fatalf("competing admin revocations: %v", counts)
	}
	var survivor string
	if err := db.QueryRowContext(t.Context(), `SELECT principal_id FROM cmp_memberships
		WHERE tenant_id='lab' AND project_id='compute' AND role='admin' AND active`).Scan(&survivor); err != nil {
		t.Fatal(err)
	}
	switch survivor {
	case "admin-browser":
		requireFreshnessStatus(t, sendBrowser("PUT", members+"/"+survivor, browserAdmin, `"1"`, inactiveAdmin, true), 409)
	case "admin-service":
		service("PUT", members+"/"+survivor, admin, `"1"`, inactiveAdmin, 409)
	default:
		t.Fatalf("unexpected remaining administrator %q", survivor)
	}
}
