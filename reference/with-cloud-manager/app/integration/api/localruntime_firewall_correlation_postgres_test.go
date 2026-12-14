//go:build linux || darwin

package apitest

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceFirewallScanCorrelation(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := seedWorkspaceEditActors(t, db)
	diagnosticExec(t, db, `INSERT INTO cmp_projects VALUES ('tenant','other');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
			('tenant','agent2','service','test','agent2'),('tenant','agent3','service','test','agent3');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
			('tenant','project','agent2','viewer'),('tenant','other','agent3','viewer'),
			('tenant','other','admin','admin');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id) VALUES
			('tenant','project','agent2'),('tenant','other','agent3')`)
	for _, name := range []string{"agent2", "agent3"} {
		tokens[name] = strings.Repeat("test-scan-correlation-", 3) + name
		digest := sha256.Sum256([]byte(tokens[name]))
		diagnosticExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'tenant',$2,statement_timestamp()+interval '1 hour')`, digest[:], name)
	}
	app, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Prepare(); err != nil {
		t.Fatal(err)
	}

	const base = "/v1/tenants/tenant/projects/"
	send := func(method, path, principal, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tokens[principal])
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	send("POST", "project/local-connectors", "admin", `{"id":"first","agent":"agent"}`, 201)
	send("POST", "project/local-connectors", "admin", `{"id":"second","agent":"agent2"}`, 201)
	send("POST", "other/local-connectors", "admin", `{"id":"third","agent":"agent3"}`, 201)

	shared := strings.Repeat("a", 64)
	onlyFirst := strings.Repeat("b", 64)
	when := time.Now().UTC().Truncate(time.Second)
	observation := func(zone string, offset time.Duration, tags ...string) string {
		through := when.Add(offset)
		return workspaceJSON(t, map[string]any{"scope": zone, "from": through.Add(-time.Minute), "until": through,
			"detected": len(tags) != 0, "incomplete": false, "source_tags": tags})
	}
	assertReport := func(expected int) {
		t.Helper()
		w := send("GET", "project/firewall-scan-correlations", "viewer", "", http.StatusOK)
		if strings.Contains(w.Body.String(), shared) || strings.Contains(w.Body.String(), onlyFirst) || strings.Contains(w.Body.String(), "third") {
			t.Fatal("report disclosed source tags or another project's connector")
		}
		var result struct {
			Items []struct {
				ConnectorCount int `json:"connector_count"`
				Sites          []struct{ Connector, Scope string }
			}
		}
		testsupport.DecodeProjectData(t, w, &result)
		if len(result.Items) != expected {
			t.Fatalf("expected %d groups: %+v", expected, result)
		}
		if expected != 0 && (result.Items[0].ConnectorCount != 2 || len(result.Items[0].Sites) != 3) {
			t.Fatalf("duplicate connector counted as a site or a scope was dropped: %+v", result)
		}
	}
	first, second, third := "project/local-connectors/first/firewall-scan",
		"project/local-connectors/second/firewall-scan", "other/local-connectors/third/firewall-scan"
	send("PUT", first, "agent2", observation("border", 0, shared), 403)
	send("PUT", first, "agent", observation("border", 0, shared, shared), 400)
	send("PUT", first, "agent", observation("border", 0, shared, onlyFirst), 200)
	send("PUT", first, "agent", observation("second-zone", 0, shared), 200)
	send("PUT", third, "agent3", observation("border", 0, shared), 200)
	assertReport(0)
	send("PUT", second, "agent2", observation("border", time.Second, shared), 200)
	send("PUT", second, "agent2", observation("border", 0, onlyFirst), 200)
	assertReport(1)
	send("GET", "other/firewall-scan-correlations", "viewer", "", 403)
	send("GET", "project/firewall-scan-correlations?include=source_tags", "admin", "", 400)

	send("PUT", second, "agent2", observation("border", 2*time.Second), 200)
	assertReport(0)
	send("PUT", second, "agent2", observation("border", 3*time.Second, shared), 200)
	assertReport(1)
	send("DELETE", "project/local-connectors/second", "admin", "", 200)
	assertReport(0)

	diagnosticExec(t, db, `UPDATE cmp_local_firewall_scan_watermarks SET observed_through=statement_timestamp()-interval '6 minutes'`)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := localruntime.EvaluateFirewallScanAlerts(t.Context(), tx, "tenant", "project"); err != nil {
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			t.Errorf("rollback failed: %v", rollbackErr)
		}
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_local_firewall_scan_watermarks
		WHERE project_id='project' AND source_tags<>'[]'`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("expired source tags remained: %d, %v", kept, err)
	}
}
