package apitest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const diagnosticsConnectorList = "/v1/tenants/tenant/projects/project/local-connectors"
const diagnosticsSite = diagnosticsConnectorList + "/site"
const diagnosticsRoute = diagnosticsSite + "/diagnostics"

func TestAcceptanceLocalDiagnosticTimeline(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("GET", "/readyz", "", "", 200, nil)
	registerDiagnosticSources(t, send)

	var page localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute, "viewer", "", 200, &page)
	if page.Status != "online" {
		t.Fatalf("connector status: %+v", page)
	}
	diagnosticExec(t, db, `UPDATE cmp_local_connectors
		SET last_seen_at=clock_timestamp()-interval '105 seconds' WHERE connector_id='site'`)
	send("GET", diagnosticsRoute+"?source=connector", "viewer", "", 200, &page)
	if page.Status != "offline" || !diagnosticContains(page, "connector", "offline", "offline") {
		t.Fatalf("missing active outage: %+v", page)
	}
	update := diagnosticHostReport(2, "failed")
	send("PUT", diagnosticsSite+"/observation", "agent", update, 200, nil)
	send("PUT", diagnosticsSite+"/observation", "agent", update, 200, nil)
	send("PUT", diagnosticsSite+"/observation", "agent", `{"sequence":3}`, 200, nil)
	send("GET", diagnosticsRoute+"?source=connector", "viewer", "", 200, &page)
	if page.Status != "online" || !diagnosticContains(page, "connector", "recovered", "online") {
		t.Fatalf("missing recovered outage: %+v", page)
	}
	offline := 0
	for _, item := range page.Items {
		if item.Code == "offline" {
			offline++
		}
	}
	if offline != 1 {
		t.Fatalf("expected exactly one recorded outage, got %d", offline)
	}
	send("GET", diagnosticsRoute+"?source=host", "viewer", "", 200, &page)
	if len(page.Items) != 2 || !diagnosticContains(page, "host", "service_observed", "active") ||
		!diagnosticContains(page, "host", "service_state_changed", "failed") {
		t.Fatalf("missing deduplicated service transition: %+v", page)
	}
	send("PUT", diagnosticsSite+"/observation", "agent", diagnosticHostReport(4, ""), 200, nil)
	send("GET", diagnosticsRoute+"?source=host", "viewer", "", 200, &page)
	if !diagnosticContains(page, "host", "service_unobserved", "") {
		t.Fatalf("missing service coverage change: %+v", page)
	}

	send("GET", diagnosticsRoute+"?source=operation", "viewer", "", 200, &page)
	if len(page.Items) != 1 || !diagnosticContains(page, "operation", "requested", "") {
		t.Fatalf("cross-connector audit exposure or missing request: %+v", page)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=operation", "viewer", "", 200, &page)
	if len(page.Items) != 2 || !diagnosticContains(page, "operation", "approved", "") {
		t.Fatalf("missing scoped approval: %+v", page)
	}
	diagnosticExec(t, db, `UPDATE cmp_project_audit SET local_connector_id=NULL
		WHERE local_connector_id='other' AND resource_kind='local_operation'`)
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=operation", "viewer", "", 200, &page)
	if len(page.Items) != 1 || !diagnosticContains(page, "operation", "requested", "") {
		t.Fatalf("legacy operation should include only verifiable phases: %+v", page)
	}

	seedDiagnosticRows(t, db)
	raw := send("GET", diagnosticsRoute+"?source=pod", "viewer", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].Context != "cluster/default" ||
		!diagnosticContains(page, "pod", "FailedMount", "Warning") || strings.Contains(raw, "sensitive-fragment") {
		t.Fatalf("unexpected Pod event scope or content: %s", raw)
	}
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &page)
	if len(page.Items) != 3 || !diagnosticContains(page, "alert", "opened", "") ||
		!diagnosticContains(page, "alert", "acknowledged", "") || !diagnosticContains(page, "alert", "resolved", "aligned") {
		t.Fatalf("unexpected alert lifecycle: %+v", page)
	}
	assertDiagnosticPagination(t, db, send)
	send("GET", diagnosticsRoute, "", "", 401, nil)
	send("GET", strings.Replace(diagnosticsRoute, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	send("GET", diagnosticsConnectorList+"/unknown/diagnostics", "viewer", "", 404, nil)
	for _, query := range []string{"source=secret", "window=3h", "after=invalid", "window=1h&window=7d", "unused=x"} {
		send("GET", diagnosticsRoute+"?"+query, "viewer", "", 400, nil)
	}
}

type diagnosticSend func(method, target, actor, body string, status int, out any) string

func diagnosticSender(t *testing.T, handler http.Handler, actors map[string]string) diagnosticSend {
	t.Helper()
	return func(method, target, actor, body string, status int, out any) string {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if actor != "" {
			req.Header.Set("Authorization", "Bearer "+actors[actor])
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %s", method, req.URL.Path, w.Code, status, w.Body.String())
		}
		if out != nil {
			testsupport.DecodeProjectData(t, w, out)
		}
		return w.Body.String()
	}
}

func seedDiagnostics(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	actors := seedWorkspaceEditActors(t, db)
	actors["agent2"] = strings.Repeat("diagnostics-fixture-", 3) + "agent2"
	hash := sha256.Sum256([]byte(actors["agent2"]))
	diagnosticExec(t, db, `INSERT INTO cmp_projects VALUES ('tenant','restricted');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','agent2','service','test','agent2');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','project','agent2','viewer');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id) VALUES ('tenant','project','agent2')`)
	diagnosticExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','agent2',statement_timestamp()+interval '1 hour')`, hash[:])
	return actors
}

func registerDiagnosticSources(t *testing.T, send diagnosticSend) {
	t.Helper()
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)
	send("PUT", diagnosticsSite+"/observation", "agent", diagnosticHostReport(1, "active"), 200, nil)
	digest := strings.Repeat("1", 64)
	payload, err := json.Marshal(localruntime.OperationInput{ID: "shared", Plan: localruntime.OperationPlan{
		Kind: "compose", Target: "dev", Action: "start", Version: "v1", SHA256: digest, ArtifactSHA256: digest,
	}})
	if err != nil {
		t.Fatal(err)
	}
	send("POST", diagnosticsSite+"/operations", "admin", string(payload), 201, nil)
	send("POST", diagnosticsConnectorList+"/other/operations", "admin", string(payload), 201, nil)
	send("PUT", diagnosticsConnectorList+"/other/operations/shared/review", "reviewer", `{"action":"approve","sha256":"`+digest+`"}`, 200, nil)
}

func diagnosticHostReport(sequence int, service string) string {
	states := "{}"
	if service != "" {
		states = fmt.Sprintf(`{"k3s.service":%q}`, service)
	}
	return fmt.Sprintf(`{"sequence":%d,"resources":[{"id":"host","name":"host","kind":"linux-host","state":"running",
		"utilization":{"source":"linux-proc","measured_at":%q,"window_ms":1000},"host":{"services":%s}}]}`,
		sequence, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), states)
}

func seedDiagnosticRows(t *testing.T, db *sql.DB) {
	t.Helper()
	diagnosticExec(t, db, `INSERT INTO cmp_container_monitor_sources
		(tenant_id,project_id,connector_id,engine,identity_digest,colima,last_attempt,unavailable,log_available,report_digest)
		SELECT 'tenant','project',site,'docker-dev',repeat('1',64),'',statement_timestamp(),false,false,''
		FROM (VALUES ('site'),('other')) AS fixture(site);
		INSERT INTO cmp_container_monitor_events (tenant_id,project_id,connector_id,engine,at,container_id,code)
		SELECT 'tenant','project','site','docker-dev',statement_timestamp()-interval '1 minute',lpad(i::text,64,'0'),'restarted'
		FROM generate_series(1,55) AS fixture(i);
		INSERT INTO cmp_container_monitor_events VALUES
			('tenant','project','other','docker-dev',statement_timestamp(),repeat('f',64),'oom_killed');
		INSERT INTO cmp_pod_monitor_scopes (tenant_id,project_id,cluster_id,namespace,site,connector_id) VALUES
			('tenant','project','cluster','default','rack','site'),('tenant','project','cluster','other','rack','other');
		INSERT INTO cmp_pod_monitor_events VALUES
			('tenant','project','cluster','default','event1','pod-uid',statement_timestamp(),
			 '{"reason":"FailedMount","type":"Warning","message":"sensitive-fragment"}'),
			('tenant','project','cluster','other','event2','alien-uid',statement_timestamp(),
			 '{"reason":"Scheduled","type":"Normal"}');
		INSERT INTO cmp_project_alerts
			(tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status,
			opened_at,acknowledged_at,acknowledged_by,resolved_at,resolution_reason)
		VALUES ('tenant','project','docker_container_unhealthy','site/docker-dev/container','docker-container','','','unhealthy',
			statement_timestamp()-interval '10 minutes',statement_timestamp()-interval '5 minutes','admin',statement_timestamp(),'aligned'),
			('tenant','project','kubernetes_pod_unhealthy','cluster/other/alien-uid','kubernetes-pod','','','unhealthy',
			statement_timestamp(),NULL,NULL,NULL,NULL)`)
}

func assertDiagnosticPagination(t *testing.T, db *sql.DB, send diagnosticSend) {
	t.Helper()
	const query = diagnosticsRoute + "?source=container&window=1h"
	var first, second localruntime.DiagnosticTimelinePage
	send("GET", query, "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatalf("unexpected first page length %d or missing continuation", len(first.Items))
	}
	diagnosticExec(t, db, `INSERT INTO cmp_container_monitor_events VALUES
		('tenant','project','site','docker-dev',statement_timestamp(),repeat('f',64),'removed')`)
	follow := "&after=" + url.QueryEscape(first.Next)
	send("GET", query+follow, "viewer", "", 200, &second)
	if len(second.Items) != 5 || second.Next != "" || !second.AsOf.Equal(first.AsOf) {
		t.Fatalf("unexpected continuation length %d or anchor %v", len(second.Items), second.AsOf)
	}
	seen := make(map[string]bool)
	for _, entry := range append(first.Items, second.Items...) {
		if entry.Source != "container" || entry.Code != "restarted" || seen[entry.ID] {
			t.Fatalf("duplicate or out-of-scope event: %+v", entry)
		}
		seen[entry.ID] = true
	}
	send("GET", strings.Replace(query, "window=1h", "window=7d", 1)+follow, "viewer", "", 400, nil)
	send("GET", strings.Replace(query, "/site/", "/other/", 1)+follow, "viewer", "", 400, nil)
}

func diagnosticContains(page localruntime.DiagnosticTimelinePage, source, code, state string) bool {
	for _, entry := range page.Items {
		if entry.Source == source && entry.Code == code && entry.State == state {
			return true
		}
	}
	return false
}

func diagnosticExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}
