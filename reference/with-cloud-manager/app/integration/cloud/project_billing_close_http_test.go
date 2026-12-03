package cloudtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/openapi"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/routers"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/identity"
)

const projectClosePath = "/v1/tenants/tenant/projects/finance/billing/close-verification"

func checkProjectCloseHTTP(t *testing.T, db *sql.DB, api http.Handler, manifest billing.ProjectCloseManifest) {
	t.Helper()
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	body = append(body, '\n')
	post := func(path, token, media string, raw []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", media)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return assertCloseResponse(t, api, req, status)
	}
	post(projectClosePath, "", "application/json", body, 401)
	post(projectClosePath, summaryViewer, "application/json", body, 403)
	post(strings.Replace(projectClosePath, "/tenant/", "/outside/", 1), summaryAdmin, "application/json", body, 400)
	otherTenant := bytes.Replace(body, []byte(`"tenant": "tenant"`), []byte(`"tenant": "outside"`), 1)
	post(strings.Replace(projectClosePath, "/tenant/", "/outside/", 1), summaryAdmin, "application/json", otherTenant, 403)
	post(projectClosePath, summaryAdmin, "text/plain", body, 415)
	post(projectClosePath, summaryAdmin, "application/json", append([]byte(`{"version":1,`), body[1:]...), 400)
	post(projectClosePath, summaryAdmin, "application/json", bytes.Repeat([]byte(" "), 1<<20+1), 413)
	result := post(projectClosePath, summaryAdmin, "application/json", body, 200)
	var evidence billingservice.ProjectCloseEvidence
	testsupport.DecodeProjectData(t, result, &evidence)
	if !evidence.Passed || evidence.ManifestSHA256 != fmt.Sprintf("%x", sha256.Sum256(body)) ||
		evidence.EligibleAccounts != 4 || evidence.Accounts[3].CurrentReport.Revision != "9007199254740993" {
		t.Fatalf("unexpected approved HTTP evidence: %+v", evidence)
	}
	wrong := bytes.Replace(body, []byte("-0.100000000001"), []byte("-0.100000000002"), 1)
	evidence = billingservice.ProjectCloseEvidence{}
	testsupport.DecodeProjectData(t, post(projectClosePath, summaryAdmin, "application/json", wrong, 200), &evidence)
	if evidence.Passed || len(evidence.Accounts) == 0 || evidence.Accounts[0].Report == nil ||
		len(evidence.Accounts[0].Report.Currencies) == 0 || !slices.Contains(evidence.Accounts[0].Report.Currencies[0].Issues, "billed_cost_mismatch") {
		t.Fatalf("incorrect currency difference: %+v", evidence)
	}
	checkProjectCloseBrowserCredential(t, db, body)
	execBillingSummary(t, db, `UPDATE cmp_billing_reports SET row_count=50001 WHERE (tenant_id,account_id,source) = ('tenant','ali','native')`)
	post(projectClosePath, summaryAdmin, "application/json", body, 422)
	execBillingSummary(t, db, `UPDATE cmp_billing_reports SET row_count=1 WHERE (tenant_id,account_id,source) = ('tenant','ali','native')`)
	checkProjectCloseConcurrency(t, db, api, body)
}

func checkProjectCloseConcurrency(t *testing.T, db *sql.DB, api http.Handler, body []byte) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	blocker, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback() }()
	if _, err := blocker.ExecContext(t.Context(), "LOCK TABLE cmp_billing_parts IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	request := func(ctx context.Context) *http.Request {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, projectClosePath, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+summaryAdmin)
		return req
	}
	first := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		api.ServeHTTP(first, request(ctx))
	}()
	pitrWait(t, "online close waiting for the archive", func(ctx context.Context) (bool, error) {
		var waiting bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE relation='cmp_billing_parts'::regclass AND NOT granted)`).Scan(&waiting)
		return waiting, err
	})
	if overloaded := assertCloseResponse(t, api, request(t.Context()), 429); overloaded.Header().Get("Retry-After") != "2" {
		t.Fatal("busy close did not report Retry-After")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled verification did not release the slot")
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	assertCloseResponse(t, api, request(t.Context()), 200)
}

func checkProjectCloseBrowserCredential(t *testing.T, db *sql.DB, body []byte) {
	t.Helper()
	const origin = "https://finance.example.test"
	const issuer = "https://issuer.example.test"
	execBillingSummary(t, db, `INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','browser','human','https://issuer.example.test','admin');
		INSERT INTO cmp_memberships VALUES ('tenant','finance','browser','admin');`)
	pki := testsupport.NewConsolePKI(t, "fixture-gateway.example")
	app, err := routers.NewAPI(db, "", &consolehttp.ConsoleConfig{Origin: origin, CertFile: pki.CertFile, KeyFile: pki.KeyFile})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	cookie, err := identity.NewBrowserSessions(db).Login(t.Context(), "tenant", issuer, "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		csrf   string
		status int
	}{{"", 403}, {consolehttp.ConsoleCSRF(cookie), 200}} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, projectClosePath, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set(consolehttp.ConsoleCSRFHeader, check.csrf)
		req.AddCookie(&http.Cookie{Name: consolehttp.ConsoleCookie, Value: cookie})
		assertCloseResponse(t, app, req, check.status)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/openapi.json", nil)
	response := httptest.NewRecorder()
	app.ServeHTTP(response, req)
	var spec openapi.Document
	if err := json.Unmarshal(response.Body.Bytes(), &spec); err != nil {
		t.Fatal(err)
	}
	op := spec.Paths["/v1/tenants/{tenant}/projects/{project}/billing/close-verification"].Post
	if op == nil || op.OperationID != "verifyProjectBillingClose" || len(op.Security) != 2 || len(op.Security[1]) != 2 ||
		op.Responses["429"].Description == "" || op.Responses["422"].Description == "" || op.RequestBody == nil {
		t.Fatalf("invalid billing close OpenAPI contract: %+v", op)
	}
	requestAccounts := op.RequestBody.Content["application/json"].Schema.Properties["accounts"].Items
	responseAccounts := op.Responses["200"].Content["application/json"].Schema.Properties["data"].Properties["accounts"].Items
	if requestAccounts == nil || requestAccounts.Properties["pull_evidence"].Properties["completion_sha256"].Type != "string" ||
		requestAccounts.Properties["pull_evidence"].Properties["archive_sha256"].Type != "string" ||
		responseAccounts == nil || responseAccounts.Properties["report"].Properties["verified_pull_evidence"].Properties["observation_sha256"].Type != "string" ||
		responseAccounts.Properties["report"].Properties["verified_pull_evidence"].Properties["archive_sha256"].Type != "string" {
		t.Fatal("billing close contract is missing pull evidence")
	}
	requestFields := op.RequestBody.Content["application/json"].Schema.Properties
	result := op.Responses["200"].Content["application/json"].Schema.Properties["data"].Properties
	controls := requestFields["allocation_totals"].Items
	verified := result["allocation"].Properties["totals"].Items
	if controls == nil || controls.Properties["center"].Type != "string" ||
		requestAccounts.Properties["allocation"].Properties["policy_sha256"].Type != "string" ||
		verified == nil || verified.Properties["expected_effective_cost"].Type != "string" ||
		responseAccounts.Properties["current_allocation"].Properties["revision"].Type != "string" {
		t.Fatal("billing close contract is missing allocation controls or evidence")
	}
}

func assertCloseResponse(t *testing.T, api http.Handler, req *http.Request, status int) *httptest.ResponseRecorder {
	t.Helper()
	result := httptest.NewRecorder()
	api.ServeHTTP(result, req)
	if result.Code != status || (status == http.StatusOK && result.Header().Get("Cache-Control") != "no-store") ||
		strings.Contains(result.Body.String(), "fixture-billing-profile") || strings.Contains(result.Body.String(), "billing-private-label") {
		t.Fatalf("close returned %d / %d: %s", result.Code, status, result.Body)
	}
	return result
}
