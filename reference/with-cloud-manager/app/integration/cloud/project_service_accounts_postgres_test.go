package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/identity"
)

func TestAcceptanceProjectServiceAccountCredentials(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	const admin = "fixture-project-service-account-administrator"
	const firstToken = "fixture-project-service-account-first-credential"
	const nextToken = "fixture-project-service-account-next-credential"
	const expiringToken = "fixture-project-service-account-expiring-credential"
	const project = "/v1/tenants/lab/projects/compute"
	const shared = "/v1/tenants/lab/projects/shared"
	const accounts = project + "/service-accounts"
	const principal = "inventory-reader"
	const credentials = accounts + "/" + principal + "/credentials"
	const member = project + "/members/" + principal
	execFreshness(t, db, `INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject)
		VALUES ('lab','credentials-admin','service','fixture','credentials-admin');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES
			('lab','compute','credentials-admin','admin'),('lab','shared','credentials-admin','admin');`)
	digest := sha256.Sum256([]byte(admin))
	execFreshness(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'lab','credentials-admin',now()+interval '10 minutes')`, digest[:])
	call := func(method, path, match, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return scheduleResponse(t, handler, method, path, admin, match, body, status)
	}
	assertAssets := func(path, token string, status int) {
		t.Helper()
		scheduleResponse(t, handler, http.MethodGet, path+"/assets", token, "", "", status)
	}
	client := httptest.NewTLSServer(handler)
	t.Cleanup(client.Close)
	run := func(command, body string, tail ...string) string {
		t.Helper()
		var output bytes.Buffer
		args := append([]string{command, "lab", "compute"}, tail...)
		if err := commands.RunGovernanceClient(t.Context(), args, client.URL, admin, strings.NewReader(body), &output, client.Client().Transport); err != nil {
			t.Fatalf("CLI %s: %v", command, err)
		}
		return output.String()
	}
	digestText := func(token string) string {
		sum := sha256.Sum256([]byte(token))
		return hex.EncodeToString(sum[:])
	}
	body := func(token, replaces string) string {
		t.Helper()
		value, err := json.Marshal(identity.ProjectCredentialInput{Digest: digestText(token), TTLSeconds: 300, Replaces: replaces})
		if err != nil {
			t.Fatal(err)
		}
		return string(value)
	}
	const create = `{"principal":"inventory-reader","role":"viewer"}`
	scheduleResponse(t, handler, "POST", accounts, freshnessToken, "", create, 403)
	call("POST", accounts, "", `{"principal":"bad/identity","role":"viewer"}`, 400)
	if created := run("service-account-create", create); !strings.Contains(created, `"principal":"inventory-reader"`) {
		t.Fatalf("missing service account in CLI response: %s", created)
	}
	call("POST", accounts, "", create, 409)
	call("POST", shared+"/service-accounts", "", create, 409)
	if listed := run("service-accounts", ""); !strings.Contains(listed, `"principal":"inventory-reader"`) ||
		strings.Contains(listed, "credentials-admin") {
		t.Fatalf("managed service account list included a deployment identity or missed the new account: %s", listed)
	}
	call("PUT", shared+"/members/"+principal, `"0"`, `{"role":"viewer","active":true}`, 404)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
		VALUES ('lab','shared','inventory-reader','viewer')`); err == nil {
		t.Fatal("database allowed a project service account into another project")
	}
	call("GET", shared+"/service-accounts/"+principal+"/credentials", "", "", 404)
	call("GET", accounts+"/credentials-admin/credentials", "", "", 404)
	call("POST", credentials, "", `{"sha256":"bad","ttl_seconds":300}`, 400)
	firstResponse := run("service-credential-issue", body(firstToken, ""), principal)
	if strings.Contains(firstResponse, firstToken) || strings.Contains(firstResponse, digestText(firstToken)) {
		t.Fatal("credential issue leaked credential material")
	}
	var first identity.ProjectCredential
	if err := json.Unmarshal([]byte(firstResponse), &first); err != nil || first.ID == "" || first.Status != "active" {
		t.Fatalf("invalid issue response: %v %+v", err, first)
	}
	assertAssets(project, firstToken, 200)
	assertAssets(project, digestText(firstToken), 401)
	assertAssets(shared, firstToken, 403)
	assertAssets("/v1/tenants/foreign/projects/compute", firstToken, 403)
	call("POST", credentials, "", body(firstToken, first.ID), 409)
	assertAssets(project, firstToken, 200)

	execFreshness(t, db, `ALTER TABLE cmp_project_audit ADD CONSTRAINT reject_test_service_issue
		CHECK (action<>'issue-project-service-credential') NOT VALID`)
	call("POST", credentials, "", body(nextToken, first.ID), 503)
	assertAssets(project, firstToken, 200)
	assertAssets(project, nextToken, 401)
	execFreshness(t, db, "ALTER TABLE cmp_project_audit DROP CONSTRAINT reject_test_service_issue")

	var rotated identity.ProjectCredential
	testsupport.DecodeProjectData(t, call("POST", credentials, "", body(nextToken, first.ID), 201), &rotated)
	var retry identity.ProjectCredential
	testsupport.DecodeProjectData(t, call("POST", credentials, "", body(nextToken, first.ID), 201), &retry)
	if retry.ID != rotated.ID || !retry.ExpiresAt.Equal(rotated.ExpiresAt) {
		t.Fatalf("retry changed the credential or expiry: %+v / %+v", rotated, retry)
	}
	assertAssets(project, firstToken, 401)
	assertAssets(project, nextToken, 200)
	call("POST", credentials, "", body(expiringToken, first.ID), 409)
	call("DELETE", shared+"/service-accounts/"+principal+"/credentials/"+rotated.ID, "", "", 404)
	call("PUT", member, `"1"`, `{"role":"viewer","active":false}`, 200)
	assertAssets(project, nextToken, 403)
	call("POST", credentials, "", body(expiringToken, ""), 409)
	call("PUT", member, `"2"`, `{"role":"viewer","active":true}`, 200)
	assertAssets(project, nextToken, 200)
	if value := run("service-credential-revoke", "", principal, rotated.ID); !strings.Contains(value, `"status":"revoked"`) {
		t.Fatalf("invalid CLI revoke response: %s", value)
	}
	call("DELETE", credentials+"/"+rotated.ID, "", "", 200)
	assertAssets(project, nextToken, 401)

	var expiring identity.ProjectCredential
	testsupport.DecodeProjectData(t, call("POST", credentials, "", body(expiringToken, ""), 201), &expiring)
	expiringDigest := sha256.Sum256([]byte(expiringToken))
	execFreshness(t, db, `UPDATE cmp_service_tokens SET expires_at=now()-interval '1 second' WHERE token_hash=$1`, expiringDigest[:])
	assertAssets(project, expiringToken, 401)
	if value := run("service-credentials", "", principal); !strings.Contains(value, `"status":"expired"`) ||
		strings.Contains(value, digestText(expiringToken)) || strings.Contains(value, expiringToken) {
		t.Fatalf("unexpected credential list: %s", value)
	}
	var page identity.ProjectCredentialPage
	testsupport.DecodeProjectData(t, call("GET", credentials+"?limit=1", "", "", 200), &page)
	if len(page.Items) != 1 || page.Next == "" {
		t.Fatalf("missing credential cursor: %+v", page)
	}
	testsupport.DecodeProjectData(t, call("GET", credentials+"?limit=1&after="+page.Next, "", "", 200), &page)

	var history audit.Page
	testsupport.DecodeProjectData(t, call("GET", project+"/audit?category=project_access", "", "", 200), &history)
	if len(history.Items) != 8 {
		t.Fatalf("unexpected service account audit count: %+v", history.Items)
	}
	for _, item := range history.Items {
		if item.Actor != "credentials-admin" || strings.Contains(item.Outcome, digestText(expiringToken)) {
			t.Fatalf("unexpected audit metadata: %+v", item)
		}
	}

	const managerToken = "fixture-project-service-account-manager-credential"
	const replacementManager = "fixture-project-service-account-manager-replacement"
	call("PUT", member, `"3"`, `{"role":"admin","active":true}`, 200)
	const originalAdmin = project + "/members/credentials-admin"
	const stepDown = `{"role":"viewer","active":true}`
	call("PUT", originalAdmin, `"1"`, stepDown, 409)
	var manager identity.ProjectCredential
	testsupport.DecodeProjectData(t, call("POST", credentials, "", body(managerToken, ""), 201), &manager)
	call("PUT", originalAdmin, `"1"`, stepDown, 200)
	scheduleResponse(t, handler, "DELETE", credentials+"/"+manager.ID, managerToken, "", "", 409)
	scheduleResponse(t, handler, "GET", accounts, managerToken, "", "", 200)
	scheduleResponse(t, handler, "POST", credentials, managerToken, "", body(replacementManager, manager.ID), 201)
	scheduleResponse(t, handler, "GET", accounts, managerToken, "", "", 401)
	scheduleResponse(t, handler, "GET", accounts, replacementManager, "", "", 200)
}
