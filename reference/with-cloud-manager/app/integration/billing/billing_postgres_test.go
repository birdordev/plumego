package billingtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"with-cloud-manager/app"
	cloudcommands "with-cloud-manager/app/commands"
	"with-cloud-manager/app/routers"
	billingservice "with-cloud-manager/app/services/billing"
	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/dbtest"
)

func TestBillingAPIAndStorageCommands(t *testing.T) {
	db := dbtest.Open(t)
	ctx := t.Context()
	if err := app.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO cmp_tenants VALUES ('tenant'),('outside');
		INSERT INTO cmp_projects VALUES ('tenant','finance'),('tenant','shared'),('outside','finance');
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES
		    ('tenant','admin','service','test','admin'),('tenant','viewer','service','test','viewer');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES
		    ('tenant','finance','admin','admin'),('tenant','shared','admin','admin'),('tenant','finance','viewer','viewer');
		INSERT INTO cmp_cloud_accounts(tenant_id,account_id,project_id,provider,remote_identity,credential_ref,mode)
		VALUES ('tenant','cloud','finance','alibaba-ecs','10002','fixture','read_only');
		INSERT INTO cmp_cloud_account_grants(tenant_id,account_id,project_id) VALUES ('tenant','cloud','shared')`); err != nil {
		t.Fatal(err)
	}
	tokens := make(map[string]string)
	for _, name := range []string{"admin", "viewer"} {
		token := strings.Repeat(name, 12)
		hash := sha256.Sum256([]byte(token))
		if _, err := db.ExecContext(ctx, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'tenant',$2,statement_timestamp()+interval '1 hour')`, hash[:], name); err != nil {
			t.Fatal(err)
		}
		tokens[name] = token
	}
	fixture := t.TempDir()
	manifest := filepath.Join(fixture, "billing.json")
	source := filepath.Join(fixture, "export.csv")
	if err := os.WriteFile(manifest, []byte(`{"provider":"alibaba-ecs","offset_minutes":480,"expected_billed":{"CNY":"0.1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	original := []byte("BillingAccountId,BillingCurrency,BilledCost,EffectiveCost,ProviderName,BillingPeriodStart,BillingPeriodEnd,ResourceId\n" +
		"10002,CNY,0.1,0.08,Alibaba Cloud,2026-10-31T16:00:00Z,2026-11-30T16:00:00Z,test-sensitive-resource\n")
	if err := os.WriteFile(source, original, 0o600); err != nil {
		t.Fatal(err)
	}
	common := []string{"tenant", "finance", "cloud", "2026-11", billing.Focus}
	commands := func(command string, rest ...string) []string {
		return append(append([]string{command}, common...), rest...)
	}
	var out bytes.Buffer
	if err := billingservice.RunBillingStorageCommand(ctx, db, commands("billing-import", "0", manifest, source), &out); err != nil {
		t.Fatal(err)
	}
	var imported billing.Report
	if err := json.Unmarshal(out.Bytes(), &imported); err != nil || imported.Revision != 1 || imported.Rows != 1 {
		t.Fatalf("import receipt %s: %v", out.String(), err)
	}
	approved := billing.CloseManifest{Version: 1, Tenant: "tenant", Project: "finance", Account: "cloud",
		Period: "2026-11", Source: billing.Focus, Provider: "alibaba-ecs", Revision: 1, ReportSHA256: imported.Digest,
		Totals: []billing.CloseControl{{Currency: "CNY", Billed: "+0.100", Effective: new("0.08")}}}
	checkBillingClose(t, db, approved, "")
	checkBillingCloseMismatches(t, db, approved)

	policy := filepath.Join(fixture, "allocation.json")
	if err := os.WriteFile(policy, []byte(`{"default":[{"center":"product","weight":7500},{"center":"operations","weight":2500}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := billingservice.RunBillingStorageCommand(ctx, db, commands("billing-allocate", "1", "0", policy), &out); err != nil {
		t.Fatal(err)
	}
	var allocation billing.Allocation
	if err := json.Unmarshal(out.Bytes(), &allocation); err != nil || allocation.Revision != 1 || allocation.ReportDigest != imported.Digest {
		t.Fatalf("allocation receipt %s: %v", out.String(), err)
	}
	out.Reset()
	if err := billingservice.RunBillingStorageCommand(ctx, db, commands("billing-allocation-replay", "1", "1"), &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := billingservice.RunBillingStorageCommand(ctx, db, commands("billing-replay", "1"), &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := billingservice.RunBillingStorageCommand(ctx, db, commands("billing-source", "1", "1"), &out); err != nil || !bytes.Equal(original, out.Bytes()) {
		t.Fatalf("source export bytes=%d: %v", out.Len(), err)
	}

	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app)
	defer server.Close()
	out.Reset()
	if err := cloudcommands.RunBillingClient(ctx, append([]string{"get"}, common...), server.URL, tokens["admin"], nil, &out, nil); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`"billed_cost":"0.100000000000"`, `"effective_cost":"0.080000000000"`, `"variance":"0.000000000000"`, imported.Digest} {
		if !strings.Contains(out.String(), text) {
			t.Fatalf("report lacks %s: %s", text, out.String())
		}
	}
	if strings.Contains(out.String(), "test-sensitive-resource") || strings.Contains(out.String(), "10002") {
		t.Fatal("raw billing scope or line returned in summary")
	}

	get := func(path, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("GET %s: %d %s", path, response.Code, response.Body)
		}
		return response
	}
	query := "?account=cloud&period=2026-11&source=focus-1.0"
	path := "/v1/tenants/tenant/projects/finance/billing/reports"
	token := tokens["admin"]
	got := get(path+query+"&revision=1", token, http.StatusOK)
	if got.Header().Get("Cache-Control") != "no-store" || got.Header().Get("ETag") != `"1"` {
		t.Fatalf("report headers: %v", got.Header())
	}
	get(path+query, "", http.StatusUnauthorized)
	get(path+query, tokens["viewer"], http.StatusForbidden)
	get(path+query+"&revision=2", token, http.StatusNotFound)
	get(path+query+"&account=repeated", token, http.StatusBadRequest)
	get(path+query+"&revision=0", token, http.StatusBadRequest)
	get(strings.Replace(path, "finance", "shared", 1)+query, token, http.StatusForbidden)
	get(strings.Replace(path, "tenant/projects", "outside/projects", 1)+query, token, http.StatusForbidden)
	openAPI := get("/openapi.json", "", http.StatusOK)
	if !strings.Contains(openAPI.Body.String(), "getBillingReport") || !strings.Contains(openAPI.Body.String(), "getBillingAllocation") {
		t.Fatal("billing or allocation route missing from strict OpenAPI")
	}
	allocations := strings.Replace(path, "/reports", "/allocations", 1)
	view := get(allocations+query+"&revision=1&allocation_revision=1", token, http.StatusOK)
	if view.Header().Get("Cache-Control") != "no-store" || !strings.Contains(view.Body.String(), `"billed_cost":"0.075000000000"`) ||
		strings.Contains(view.Body.String(), "test-sensitive-resource") {
		t.Fatalf("allocation HTTP response: %s", view.Body)
	}
	get(allocations+query+"&allocation_revision=1", token, http.StatusBadRequest)
	get(allocations+query+"&revision=1&allocation_revision=02", token, http.StatusBadRequest)
	get(allocations+query, tokens["viewer"], http.StatusForbidden)
	get(strings.Replace(allocations, "finance", "shared", 1)+query, token, http.StatusForbidden)
	out.Reset()
	if err := cloudcommands.RunBillingClient(ctx, append([]string{"allocation-get"}, common...), server.URL, token, nil, &out, nil); err != nil ||
		!strings.Contains(out.String(), allocation.PolicyDigest) {
		t.Fatalf("allocation-get output: %s, %v", out.String(), err)
	}
	changed := bytes.Replace(original, []byte(",0.1,"), []byte(",0.2,"), 1)
	if err := os.WriteFile(source, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := billingservice.RunBillingStorageCommand(ctx, db, commands("billing-import", "1", manifest, source), &out); err != nil {
		t.Fatal(err)
	}
	checkBillingClose(t, db, approved, "report_superseded")
	get(allocations+query, token, http.StatusNotFound)
	get(allocations+query+"&revision=1", token, http.StatusOK)
	exerciseBillingAllocationPublication(t, db, server, common, tokens)
	checkBillingAllocationArchive(t, db, commands("billing-allocation-replay", "1", "1"), allocation)
	if _, err := db.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET project_id='shared' WHERE account_id='cloud'"); err != nil {
		t.Fatal(err)
	}
	get(path+query, token, http.StatusForbidden)
	get(strings.Replace(path, "finance", "shared", 1)+query, token, http.StatusNotFound)
}

func checkBillingAllocationArchive(t *testing.T, db *sql.DB, args []string, original billing.Allocation) {
	t.Helper()
	ctx := t.Context()
	var out bytes.Buffer
	replay := func(want error) {
		t.Helper()
		out.Reset()
		err := billingservice.RunBillingStorageCommand(ctx, db, args, &out)
		if !errors.Is(err, want) || (want != nil && out.Len() != 0) {
			t.Fatalf("allocation archive replay: %v, want %v, wrote %d bytes", err, want, out.Len())
		}
	}
	replay(nil)
	var old billing.AllocationReplay
	if err := json.Unmarshal(out.Bytes(), &old); err != nil || old.ReportCurrent || old.ReportRevision != original.ReportRevision ||
		old.Revision != original.Revision || old.ReportDigest != original.ReportDigest || !reflect.DeepEqual(old.Totals, original.Totals) {
		t.Fatalf("billing correction changed historical allocation: %+v %v", old.Allocation, err)
	}

	const history = ` WHERE report_id=(SELECT id FROM cmp_billing_reports WHERE revision=1 AND project_id='finance' AND account_id='cloud')`
	change := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query+history, args...); err != nil {
			t.Fatal(err)
		}
	}
	change(`UPDATE cmp_billing_lines SET resource_id=$1`, "changed-resource")
	replay(billing.ErrCorrupt)
	change(`UPDATE cmp_billing_lines SET resource_id=$1`, "test-sensitive-resource")
	replay(nil)
	change(`UPDATE cmp_billing_parts SET raw=set_byte(raw,0,88)`)
	replay(billing.ErrCorrupt)
}

func checkBillingCloseMismatches(t *testing.T, db *sql.DB, approved billing.CloseManifest) {
	t.Helper()
	changed := approved
	changed.ReportSHA256 = strings.Repeat("a", 64)
	checkBillingClose(t, db, changed, "report_digest_mismatch")

	changed = approved
	changed.Totals = []billing.CloseControl{{Currency: "CNY", Billed: "0.100000000001", Effective: new("0.08")}}
	checkBillingClose(t, db, changed, "billed_cost_mismatch")
	changed.Totals = []billing.CloseControl{{Currency: "CNY", Billed: "0.1", Effective: new("0.09")}}
	checkBillingClose(t, db, changed, "effective_cost_mismatch")
	changed.Totals = []billing.CloseControl{{Currency: "USD", Billed: "0.1"}}
	mismatched := checkBillingClose(t, db, changed, "currency_missing")
	if len(mismatched.Currencies) != 2 || len(mismatched.Currencies[1].Issues) != 1 ||
		mismatched.Currencies[1].Issues[0] != "currency_unapproved" {
		t.Fatalf("unexpected currency was not detected: %+v", mismatched.Currencies)
	}
}

func checkBillingClose(t *testing.T, db *sql.DB, approved billing.CloseManifest, wantIssue string) billing.CloseReport {
	t.Helper()
	path := filepath.Join(t.TempDir(), "approval.json")
	raw, err := json.Marshal(approved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"billing-verify-close", path}
	if !app.ValidCommand(args) {
		t.Fatal("approved close command is not registered")
	}
	var out bytes.Buffer
	err = billingservice.RunBillingStorageCommand(t.Context(), db, args, &out)
	var verified struct {
		billing.CloseReport
		ManifestSHA256 string `json:"manifest_sha256"`
	}
	wantPass := wantIssue == ""
	if decodeErr := json.Unmarshal(out.Bytes(), &verified); decodeErr != nil || (err == nil) != wantPass ||
		verified.Passed != wantPass || verified.ManifestSHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) ||
		!strings.Contains(out.String(), wantIssue) || strings.Contains(out.String(), "test-sensitive-resource") ||
		strings.Contains(out.String(), "10002") {
		t.Fatalf("closing result: output=%s run=%v decode=%v", out.String(), err, decodeErr)
	}
	return verified.CloseReport
}
