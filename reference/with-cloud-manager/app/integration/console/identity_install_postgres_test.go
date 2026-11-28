package consoletest

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	cloudmanager "with-cloud-manager/app"
	"with-cloud-manager/app/commands"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
)

func TestAcceptanceTenantIdentityInstall(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	if err := cloudmanager.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	installer := identity.NewIdentityInstaller(db)
	const issuer, origin, gatewayDNS = "https://identity.example.test", "https://console.example.test", "identity-proxy.example.test"
	const bootstrap = `{"tenant":"lab","project":"ops","principal":"lead","issuer":"https://identity.example.test","subject":"unlisted-lead-subject"}`
	const register = `{"tenant":"lab","principal":"reviewer","issuer":"https://identity.example.test","subject":"unlisted-review-subject"}`
	run := func(body string, args ...string) (string, error) {
		var output bytes.Buffer
		err := commands.RunIdentityInstall(ctx, installer, args, strings.NewReader(body), &output)
		return output.String(), err
	}
	install := func(body string, wantCreated bool, args ...string) identity.IdentityInstallResult {
		t.Helper()
		out, err := run(body, args...)
		if err != nil || strings.Contains(out, "unlisted-") || strings.Contains(out, issuer) {
			t.Fatalf("identity install returned an error or unsafe output: %v", err)
		}
		var result identity.IdentityInstallResult
		if err := json.Unmarshal([]byte(out), &result); err != nil || result.Created != wantCreated {
			t.Fatalf("invalid provisioning result: %q (%v)", out, err)
		}
		return result
	}
	fail := func(body string, want error, args ...string) {
		t.Helper()
		result, err := run(body, args...)
		if result != "" || !errors.Is(err, want) {
			t.Fatalf("identity install: got output or error %v, want %v", err, want)
		}
	}
	exec := func(sql string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}

	fail(register, identity.ErrIdentityTenantMissing, "register-human")
	fail(strings.Replace(bootstrap, `"project":"ops"`, `"project":"wrong","project":"ops"`, 1), identity.ErrIdentityInstallInvalid, "bootstrap")
	fail(strings.Replace(bootstrap, "https://", "http://", 1), identity.ErrIdentityInstallInvalid, "bootstrap")
	fail(strings.Replace(bootstrap, "unlisted-lead-subject", "ambiguous,subject", 1), identity.ErrIdentityInstallInvalid, "bootstrap")
	fail(strings.Replace(bootstrap, `"principal":"lead"`, `"principal":"lead","role":"operator"`, 1), identity.ErrIdentityInstallInvalid, "bootstrap")

	type outcome struct {
		raw string
		err error
	}
	start, replies := make(chan struct{}), make(chan outcome, 2)
	for range cap(replies) {
		go func() {
			<-start
			raw, err := run(bootstrap, "bootstrap")
			replies <- outcome{raw, err}
		}()
	}
	close(start)
	var creations int
	for range cap(replies) {
		reply := <-replies
		if reply.err != nil || strings.Contains(reply.raw, "unlisted-") {
			t.Fatalf("concurrent provisioning failed: %v", reply.err)
		}
		var value identity.IdentityInstallResult
		if err := json.Unmarshal([]byte(reply.raw), &value); err != nil || value.Project != "ops" {
			t.Fatalf("concurrent provisioning returned an invalid response: %v", err)
		}
		if value.Created {
			creations++
		}
	}
	if creations != 1 {
		t.Fatalf("concurrent bootstrap created %d projects", creations)
	}
	exec(`INSERT INTO cmp_projects VALUES ('lab','existing')`)
	fail(strings.Replace(bootstrap, `"ops"`, `"existing"`, 1), identity.ErrIdentityInstallConflict, "bootstrap")
	fail(strings.Replace(bootstrap, "unlisted-lead-subject", "wrong-subject", 1), identity.ErrIdentityInstallConflict, "bootstrap")
	fail(strings.Replace(bootstrap, `"lead"`, `"rogue"`, 1), identity.ErrIdentityInstallConflict, "bootstrap")
	install(register, true, "register-human")
	install(register, false, "register-human")
	fail(strings.Replace(register, `"reviewer"`, `"other"`, 1), identity.ErrIdentityInstallConflict, "register-human")
	install(strings.Replace(bootstrap, `"ops"`, `"planning"`, 1), true, "bootstrap")

	pki := testsupport.NewConsolePKI(t, gatewayDNS)
	env := map[string]string{"CLOUD_MANAGER_CONSOLE_ORIGIN": origin, "CLOUD_MANAGER_CONSOLE_ISSUER": issuer,
		"CLOUD_MANAGER_CONSOLE_PROXY_DNS": gatewayDNS, "CLOUD_MANAGER_CONSOLE_PROXY_CA": pki.CaFile,
		"CLOUD_MANAGER_CONSOLE_CERT": pki.CertFile, "CLOUD_MANAGER_CONSOLE_KEY": pki.KeyFile}
	config, err := consolehttp.LoadConsoleConfig(func(key string) string { return env[key] })
	if err != nil || config == nil {
		t.Fatalf("console fixture configuration: %v", err)
	}
	site := serveConsoleReplica(t, db, *config)
	trusted, direct := pki.Client(pki.Gateway), pki.Client(tls.Certificate{})
	defer trusted.CloseIdleConnections()
	defer direct.CloseIdleConnections()
	call := func(client *http.Client, method, path, body string, cookie *http.Cookie, headers map[string]string, status int) ([]byte, []*http.Cookie) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, site+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("%s %s: status %d, want %d, read error %v", method, path, response.StatusCode, status, err)
		}
		return raw, response.Cookies()
	}
	login := func(client *http.Client, subject string, status int) *http.Cookie {
		t.Helper()
		_, cookies := call(client, "POST", "/console/login", `{"tenant":"lab"}`, nil,
			map[string]string{"Origin": origin, consolehttp.ConsoleSubjectHeader: subject}, status)
		if status != 200 {
			return nil
		}
		if len(cookies) != 1 {
			t.Fatal("gateway login did not issue a browser session")
		}
		return cookies[0]
	}
	login(direct, "unlisted-lead-subject", 403)
	admin := login(trusted, "unlisted-lead-subject", 200)
	login(trusted, "unlisted-review-subject", 403)
	const scope = "/v1/tenants/lab/projects/ops"
	call(direct, "GET", scope+"/members", "", admin, nil, 200)
	call(direct, "PUT", scope+"/members/reviewer", `{"role":"viewer","active":true}`, admin,
		map[string]string{"Origin": origin, "If-Match": `"0"`, consolehttp.ConsoleCSRFHeader: consolehttp.ConsoleCSRF(admin.Value)}, 200)
	reader := login(trusted, "unlisted-review-subject", 200)
	call(direct, "GET", scope+"/assets", "", reader, nil, 200)
	call(direct, "GET", scope+"/members", "", reader, nil, 403)
	call(direct, "GET", "/v1/tenants/lab/projects/existing/assets", "", reader, nil, 403)
	exec(`UPDATE cmp_memberships SET role='viewer' WHERE (tenant_id,project_id,principal_id)=('lab','ops','lead')`)
	install(bootstrap, false, "bootstrap")
	call(direct, "GET", scope+"/members", "", admin, nil, 403)

	history := func(args ...string) identity.IdentityInstallHistory {
		t.Helper()
		raw, err := run("", args...)
		var page identity.IdentityInstallHistory
		if err != nil || strings.Contains(raw, issuer) || strings.Contains(raw, "unlisted-") || json.Unmarshal([]byte(raw), &page) != nil {
			t.Fatalf("invalid installation history: %v", err)
		}
		return page
	}
	first := history("history", "lab", "--limit", "1")
	if len(first.Items) != 1 || first.Items[0].Action != "bootstrap-project" || first.Items[0].DBActor == "" || first.NextAfter == 0 {
		t.Fatalf("invalid first history page: %+v", first)
	}
	last := history("history", "lab", "--after", strconv.FormatInt(first.NextAfter, 10))
	if len(last.Items) != 2 || last.Items[0].Action != "register-human" || last.Items[1].SubjectID != "planning" ||
		len(history("history", "unknown").Items) != 0 {
		t.Fatalf("invalid installation history continuation: %+v", last)
	}
	exec(`ALTER TABLE cmp_project_audit ADD CONSTRAINT reject_test_bootstrap
		CHECK (action<>'bootstrap-project') NOT VALID`)
	var pending bytes.Buffer
	err = commands.RunIdentityInstall(ctx, installer, []string{"bootstrap"},
		strings.NewReader(strings.Replace(bootstrap, `"lab"`, `"rollback"`, 1)), &pending)
	if err == nil || pending.Len() != 0 || strings.Contains(err.Error(), "reject_test_bootstrap") {
		t.Fatalf("audit failure returned an unsafe or successful response: %v", err)
	}
	var inserted bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM cmp_tenants WHERE tenant_id='rollback')").Scan(&inserted); err != nil || inserted {
		t.Fatalf("failed bootstrap created a tenant: %t (%v)", inserted, err)
	}
}
