package consoletest

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/audit"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceConsoleAcrossReplicas(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, identity.MigrateServiceTokens, identity.MigrateAccounts, identity.MigrateBrowserSessions, inventory.Migrate, operations.Migrate, audit.Migrate,
	} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	const origin, issuer, proxyDNS = "https://console.example.test", "https://identity.example.test/realms/example", "identity-proxy.example.test"
	const subject = "stable-employee-subject"
	exec(`INSERT INTO cmp_tenants VALUES ('tenant'),('external');
	    INSERT INTO cmp_projects VALUES ('tenant','admin-sandbox'),('tenant','project'),('tenant','viewer'),('tenant','hidden'),('external','project');`)
	exec(`INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
	    ('tenant','operator','human',$1,$2),('tenant','other-issuer','human','https://different.example.test','wrong-issuer'),
	    ('tenant','service','service',$1,'a-service'),('external','operator','human',$1,'other-tenant')`, issuer, subject)
	exec(`INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
	    ('tenant','admin-sandbox','operator','admin'),('tenant','project','operator','operator'),('tenant','viewer','operator','viewer'),
	    ('tenant','project','service','viewer'),
	    ('tenant','project','other-issuer','operator'),('external','project','operator','operator');
	    INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode) VALUES
	    ('tenant','account','project','aws-ec2','fixture/ref','aws:fixture','write_enabled');
	    INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
	    VALUES ('tenant','account','us-east-1','instance',1,now());
	    INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
	    SELECT scope_id,asset,description,status,1 FROM cmp_inventory_scopes
	    CROSS JOIN (VALUES ('i-01234567','fixture worker','running'),('i-76543210','receipt fixture','stopped')) AS fixtures(asset,description,status);`)
	const bearer = "fixture-console-legacy-service-token"
	hash := sha256.Sum256([]byte(bearer))
	exec(`INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
	    VALUES ($1,'tenant','service',now()+interval '5 minutes')`, hash[:])

	pki := testsupport.NewConsolePKI(t, proxyDNS)
	env := map[string]string{"CLOUD_MANAGER_CONSOLE_ORIGIN": origin, "CLOUD_MANAGER_CONSOLE_ISSUER": issuer,
		"CLOUD_MANAGER_CONSOLE_PROXY_DNS": proxyDNS, "CLOUD_MANAGER_CONSOLE_PROXY_CA": pki.CaFile,
		"CLOUD_MANAGER_CONSOLE_CERT": pki.CertFile, "CLOUD_MANAGER_CONSOLE_KEY": pki.KeyFile}
	config, err := consolehttp.LoadConsoleConfig(func(key string) string { return env[key] })
	if err != nil || config == nil {
		t.Fatalf("valid console configuration: %v", err)
	}
	first := serveConsoleReplica(t, db, *config)
	second := serveConsoleReplica(t, db, *config)
	trusted := pki.Client(pki.Gateway)
	badGateway := pki.Client(pki.WrongDNS)
	direct := pki.Client(tls.Certificate{})
	const projectPath = "/v1/tenants/tenant/projects/project"
	request := func(t *testing.T, client *http.Client, site, method, path, body string, cookie *http.Cookie, headers http.Header, want int) ([]byte, http.Header) {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, site+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header = headers.Clone()
		if request.Header == nil {
			request.Header = make(http.Header)
		}
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = response.Body.Close() }()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != want {
			t.Fatalf("%s %s status=%d wanted=%d error=%v", method, path, response.StatusCode, want, err)
		}
		return data, response.Header
	}
	req := func(client *http.Client, site, method, path, body string, cookie *http.Cookie, headers http.Header, want int) ([]byte, http.Header) {
		t.Helper()
		return request(t, client, site, method, path, body, cookie, headers, want)
	}

	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	disabled := httptest.NewRecorder()
	app.ServeHTTP(disabled, httptest.NewRequest(http.MethodGet, "/console", nil))
	if disabled.Code != http.StatusNotFound {
		t.Fatalf("console enabled without gateway configuration: %d", disabled.Code)
	}
	html, headers := req(direct, first, http.MethodGet, "/console", "", nil, nil, http.StatusOK)
	if !strings.Contains(string(html), "/console/app.js") || !strings.Contains(string(html), "/console/styles.css") ||
		headers.Get("Cache-Control") != "no-store" ||
		!strings.Contains(headers.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("console page lacks secure asset wiring")
	}
	linked, linkedHeaders := req(direct, second, http.MethodGet, "/console?project=admin-sandbox&view=cloud-accounts", "", nil, nil, http.StatusOK)
	if string(linked) != string(html) || linkedHeaders.Get("Content-Security-Policy") != headers.Get("Content-Security-Policy") {
		t.Fatal("a workspace link must serve the same console entry point and policy")
	}
	_, headers = req(direct, first, http.MethodGet, "/console/app.js", "", nil, nil, http.StatusOK)
	if !strings.HasPrefix(headers.Get("Content-Type"), "text/javascript") || headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("console application script has unsafe media type")
	}
	styles, headers := req(direct, first, http.MethodGet, "/console/styles.css", "", nil, nil, http.StatusOK)
	if len(styles) == 0 || !strings.HasPrefix(headers.Get("Content-Type"), "text/css") ||
		headers.Get("Cache-Control") != "no-store" || headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("console stylesheet lacks content or the expected response policy")
	}
	chunks, err := fs.ReadDir(consolehttp.ConsoleChunks, "web/_embedded/assets")
	if err != nil || len(chunks) == 0 {
		t.Fatalf("console Vite chunks missing: %v", err)
	}
	for _, chunk := range chunks {
		body, headers := req(direct, first, http.MethodGet, "/console/assets/"+chunk.Name(), "", nil, nil, http.StatusOK)
		if len(body) == 0 || !strings.Contains(headers.Get("Cache-Control"), "immutable") ||
			!strings.HasPrefix(headers.Get("Content-Type"), "text/javascript") {
			t.Fatalf("Vite chunk %s was not served with the expected policy", chunk.Name())
		}
	}
	req(direct, first, http.MethodGet, "/console/assets/missing.js", "", nil, nil, http.StatusNotFound)
	loginHeaders := http.Header{"Origin": {origin}, http.CanonicalHeaderKey(consolehttp.ConsoleSubjectHeader): {subject}}
	const loginBody = `{"tenant":"tenant"}`
	req(direct, first, http.MethodPost, "/console/login", loginBody, nil, loginHeaders, http.StatusForbidden)
	req(badGateway, first, http.MethodPost, "/console/login", loginBody, nil, loginHeaders, http.StatusForbidden)
	for _, invalid := range []http.Header{
		{"Origin": {"https://other.example.test"}, http.CanonicalHeaderKey(consolehttp.ConsoleSubjectHeader): {subject}},
		{"Origin": {origin}, http.CanonicalHeaderKey(consolehttp.ConsoleSubjectHeader): {subject, "other"}},
		{"Origin": {origin}, http.CanonicalHeaderKey(consolehttp.ConsoleSubjectHeader): {"wrong-issuer"}},
		{"Origin": {origin}, http.CanonicalHeaderKey(consolehttp.ConsoleSubjectHeader): {"a-service"}},
	} {
		req(trusted, first, http.MethodPost, "/console/login", loginBody, nil, invalid, http.StatusForbidden)
	}
	req(trusted, first, http.MethodPost, "/console/login", `{"tenant":"external"}`, nil, loginHeaders, http.StatusForbidden)
	login := func(previous *http.Cookie) *http.Cookie {
		t.Helper()
		body, headers := req(trusted, first, http.MethodPost, "/console/login", loginBody, previous, loginHeaders, http.StatusOK)
		cookies := (&http.Response{Header: headers}).Cookies()
		if len(cookies) != 1 {
			t.Fatal("login did not issue a session")
		}
		cookie := cookies[0]
		if cookie.Name != consolehttp.ConsoleCookie || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode ||
			cookie.Path != "/" || cookie.Domain != "" || cookie.MaxAge != 3600 || strings.Contains(string(body), cookie.Value) {
			t.Fatal("browser session cookie is unsafe")
		}
		return cookie
	}
	cookie := login(nil)
	profile, _ := req(direct, second, http.MethodGet, "/console/session", "", cookie, nil, http.StatusOK)
	var session struct {
		Data struct {
			identity.BrowserProfile
			CSRF string
		}
	}
	if err := json.Unmarshal(profile, &session); err != nil || session.Data.Tenant != "tenant" || session.Data.Principal != "operator" ||
		len(session.Data.Projects) != 3 || session.Data.Projects[0].Role != "admin" || session.Data.Projects[1].Role != "operator" || session.Data.CSRF == "" ||
		strings.Contains(string(profile), cookie.Value) {
		t.Fatal("session not usable on another replica")
	}
	req(direct, second, http.MethodGet, projectPath+"/assets", "", cookie, nil, http.StatusOK)
	const bulkExport = projectPath + "/assets/export-large?account=account&kind=instance"
	csv, exportHeaders := req(direct, second, http.MethodGet, bulkExport, "", cookie, nil, http.StatusOK)
	if !strings.Contains(string(csv), "i-01234567,fixture worker") || exportHeaders.Get("X-Cloud-Manager-Export-Rows") != "2" ||
		exportHeaders.Get("Cache-Control") != "no-store, no-transform" || exportHeaders.Get("Content-Disposition") != `attachment; filename="assets.csv"` {
		t.Fatal("browser session did not receive the expected project download")
	}
	req(direct, second, http.MethodGet, "/v1/tenants/external/projects/project/assets/export-large", "", cookie, nil, http.StatusForbidden)
	req(direct, second, http.MethodGet, "/v1/tenants/tenant/projects/admin-sandbox/audit", "", cookie, nil, http.StatusOK)
	req(direct, second, http.MethodGet, projectPath+"/audit/export", "", cookie, nil, http.StatusForbidden)
	req(direct, second, http.MethodGet, "/v1/tenants/external/projects/project/assets", "", cookie, nil, http.StatusForbidden)
	const mutation = `{"items":[{"account":"account","region":"us-east-1","asset_id":"i-01234567","action":"stop","ownership_revision":1}]}`
	writeHeaders := http.Header{"Origin": {origin}, http.CanonicalHeaderKey(consolehttp.ConsoleCSRFHeader): {session.Data.CSRF}, "Idempotency-Key": {"console-action"}}
	req(direct, second, http.MethodPost, projectPath+"/operation-batches", mutation, cookie, nil, http.StatusForbidden)
	wrongOrigin := writeHeaders.Clone()
	wrongOrigin.Set("Origin", "https://other.example.test")
	req(direct, second, http.MethodPost, projectPath+"/operation-batches", mutation, cookie, wrongOrigin, http.StatusForbidden)
	req(direct, second, http.MethodPost, "/v1/tenants/tenant/projects/viewer/operation-batches", mutation, cookie, writeHeaders, http.StatusForbidden)
	batch, _ := req(direct, second, http.MethodPost, projectPath+"/operation-batches", mutation, cookie, writeHeaders, http.StatusAccepted)
	batchLookup, _ := req(direct, first, http.MethodGet, projectPath+"/operation-batches/by-idempotency-key", "", cookie,
		http.Header{"Idempotency-Key": {"console-action"}}, http.StatusOK)
	var acceptedBatch, recoveredBatch struct{ Data operations.BatchReceipt }
	if json.Unmarshal(batch, &acceptedBatch) != nil || json.Unmarshal(batchLookup, &recoveredBatch) != nil || recoveredBatch.Data.ID == "" ||
		recoveredBatch.Data.ID != acceptedBatch.Data.ID || len(recoveredBatch.Data.Operations) != 1 || len(acceptedBatch.Data.Operations) != 1 ||
		recoveredBatch.Data.Operations[0].ID != acceptedBatch.Data.Operations[0].ID {
		t.Fatal("browser session could not recover its batch on another replica")
	}
	var applicant string
	if err := db.QueryRowContext(ctx, "SELECT principal_id FROM cmp_operation_batches WHERE idempotency_key='console-action'").Scan(&applicant); err != nil ||
		applicant != "operator" {
		t.Fatal("browser operation lost its human requester")
	}
	legacy := http.Header{"Authorization": {"Bearer " + bearer}}
	const receiptPath = projectPath + "/operations/by-idempotency-key"
	const formInput = `{"account":"account","region":"us-east-1","asset_id":"i-76543210","action":"start"}`
	formHeaders := writeHeaders.Clone()
	formHeaders.Set("Idempotency-Key", "console-lost-form-receipt")
	formHeaders.Set("If-Match", `"1"`)
	submitted, _ := req(direct, first, http.MethodPost, projectPath+"/instance-operations", formInput, cookie, formHeaders, http.StatusAccepted)
	lookupHeaders := http.Header{"Idempotency-Key": {"console-lost-form-receipt"}}
	recovered, readHeaders := req(direct, second, http.MethodGet, receiptPath, "", cookie, lookupHeaders, http.StatusOK)
	var acceptance, lookup struct{ Data operations.AdmissionReceipt }
	if json.Unmarshal(submitted, &acceptance) != nil || json.Unmarshal(recovered, &lookup) != nil ||
		lookup.Data.ID == "" || lookup.Data != acceptance.Data || readHeaders.Get("Cache-Control") != "no-store" {
		t.Fatal("browser session could not recover the original form receipt on another replica")
	}
	legacyLookup := legacy.Clone()
	legacyLookup.Set("Idempotency-Key", "console-lost-form-receipt")
	req(direct, second, http.MethodGet, receiptPath, "", nil, legacyLookup, http.StatusNotFound)
	req(direct, second, http.MethodGet, projectPath+"/assets", "", nil, legacy, http.StatusOK)
	invalidBearer := http.Header{"Authorization": {"Bearer definitely-not-a-service-token"}}
	req(direct, second, http.MethodGet, projectPath+"/assets", "", cookie, invalidBearer, http.StatusUnauthorized)

	replacement := login(cookie)
	req(direct, second, http.MethodGet, "/console/session", "", cookie, nil, http.StatusUnauthorized)
	req(direct, second, http.MethodPost, "/console/logout", "", replacement, writeHeaders, http.StatusForbidden)
	exec("UPDATE cmp_memberships SET active=false WHERE tenant_id='tenant' AND project_id='project' AND principal_id='operator'")
	req(direct, second, http.MethodGet, receiptPath, "", replacement, lookupHeaders, http.StatusForbidden)
	req(direct, second, http.MethodGet, projectPath+"/assets", "", replacement, nil, http.StatusForbidden)
	_, denied := req(direct, second, http.MethodGet, bulkExport, "", replacement, nil, http.StatusForbidden)
	if denied.Get("Content-Disposition") != "" {
		t.Fatal("revoked browser session was offered a bulk download")
	}
	_, clear := req(direct, second, http.MethodPost, "/console/logout", "", replacement,
		http.Header{"Origin": {origin}, http.CanonicalHeaderKey(consolehttp.ConsoleCSRFHeader): {consolehttp.ConsoleCSRF(replacement.Value)}}, http.StatusOK)
	if deleted := (&http.Response{Header: clear}).Cookies(); len(deleted) != 1 || deleted[0].MaxAge >= 0 {
		t.Fatal("logout did not clear the client cookie")
	}
	req(direct, first, http.MethodGet, "/console/session", "", replacement, nil, http.StatusUnauthorized)
	expired := login(nil)
	exec("UPDATE cmp_browser_sessions SET expires_at=now()-interval '1 second'")
	req(direct, first, http.MethodGet, "/console/session", "", expired, nil, http.StatusUnauthorized)
	if removed, err := identity.NewBrowserSessions(db).PurgeExpired(ctx); err != nil || removed != 1 {
		t.Fatalf("expired cleanup count=%d error=%v", removed, err)
	}

	t.Run("bind session to the current OIDC subject", func(t *testing.T) {
		const secondSubject = "second-person"
		exec(`INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			VALUES ('tenant','second-operator','human',$1,$2)`, issuer, secondSubject)
		exec(`INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			VALUES ('tenant','admin-sandbox','second-operator','viewer')`)
		env["CLOUD_MANAGER_CONSOLE_SESSION_BINDING"] = "proxy-subject"
		strict, err := consolehttp.LoadConsoleConfig(func(key string) string { return env[key] })
		if err != nil || strict == nil {
			t.Fatalf("subject-bound console configuration: %v", err)
		}
		boundFirst := serveConsoleReplica(t, db, *strict)
		boundSecond := serveConsoleReplica(t, db, *strict)
		_, signedIn := request(t, trusted, boundFirst, http.MethodPost, "/console/login", loginBody, nil, loginHeaders, http.StatusOK)
		issued := (&http.Response{Header: signedIn}).Cookies()
		if len(issued) != 1 {
			t.Fatal("bound login did not issue a cookie")
		}
		original := issued[0]
		assets := "/v1/tenants/tenant/projects/admin-sandbox/assets"
		request(t, trusted, boundSecond, http.MethodGet, "/console/session", "", original, loginHeaders, http.StatusOK)
		request(t, trusted, boundSecond, http.MethodGet, assets, "", original, loginHeaders, http.StatusOK)
		request(t, direct, boundSecond, http.MethodGet, assets, "", original, loginHeaders, http.StatusUnauthorized)
		request(t, badGateway, boundSecond, http.MethodGet, assets, "", original, loginHeaders, http.StatusUnauthorized)
		request(t, trusted, boundSecond, http.MethodGet, "/console/session", "", original, nil, http.StatusUnauthorized)
		duplicate := loginHeaders.Clone()
		duplicate.Add(consolehttp.ConsoleSubjectHeader, secondSubject)
		request(t, trusted, boundSecond, http.MethodGet, assets, "", original, duplicate, http.StatusUnauthorized)
		changed := loginHeaders.Clone()
		changed.Set(consolehttp.ConsoleSubjectHeader, secondSubject)
		changed.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(original.Value))
		changed.Set("Idempotency-Key", "previous-oidc-batch")
		request(t, trusted, boundSecond, http.MethodGet, "/console/session", "", original, changed, http.StatusUnauthorized)
		request(t, trusted, boundSecond, http.MethodGet, assets, "", original, changed, http.StatusUnauthorized)
		request(t, trusted, boundSecond, http.MethodPost, "/v1/tenants/tenant/projects/admin-sandbox/operation-batches", mutation, original, changed, http.StatusUnauthorized)
		var count int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_operation_batches WHERE idempotency_key='previous-oidc-batch'").Scan(&count); err != nil || count != 0 {
			t.Fatalf("the previous identity admitted %d batches, error=%v", count, err)
		}
		request(t, trusted, boundSecond, http.MethodPost, "/console/logout", "", original, changed, http.StatusUnauthorized)
		request(t, trusted, boundFirst, http.MethodGet, "/console/session", "", original, loginHeaders, http.StatusOK)
		wrongIssuer := identity.WithBrowserSubject(ctx, "https://other-issuer.example.test", subject)
		if _, err := identity.NewBrowserSessions(db).Profile(wrongIssuer, original.Value); !errors.Is(err, identity.ErrUnauthenticated) {
			t.Fatalf("matching subject from a different issuer: %v", err)
		}
		_, reissued := request(t, trusted, boundSecond, http.MethodPost, "/console/login", loginBody, original, changed, http.StatusOK)
		cookies := (&http.Response{Header: reissued}).Cookies()
		if len(cookies) != 1 || cookies[0].Value == original.Value {
			t.Fatal("switching identities did not rotate the session")
		}
		request(t, trusted, boundFirst, http.MethodGet, "/console/session", "", original, loginHeaders, http.StatusUnauthorized)
		profile, _ := request(t, trusted, boundFirst, http.MethodGet, "/console/session", "", cookies[0], changed, http.StatusOK)
		var switched struct{ Data identity.BrowserProfile }
		if err := json.Unmarshal(profile, &switched); err != nil || switched.Data.Principal != "second-operator" {
			t.Fatal("the replacement session belongs to the wrong principal")
		}
		changed.Set(consolehttp.ConsoleCSRFHeader, consolehttp.ConsoleCSRF(cookies[0].Value))
		request(t, trusted, boundSecond, http.MethodPost, "/console/logout", "", cookies[0], changed, http.StatusOK)
		request(t, trusted, boundFirst, http.MethodGet, "/console/session", "", cookies[0], changed, http.StatusUnauthorized)
	})
}

func serveConsoleReplica(t *testing.T, db *sql.DB, cfg consolehttp.ConsoleConfig) string {
	t.Helper()
	app, err := routers.NewAPI(db, "", &cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ConfigureTLS(app); err != nil {
		t.Fatal(err)
	}
	server, err := app.Server()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- server.ServeTLS(listener, "", "") }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return "https://" + listener.Addr().String()
}
