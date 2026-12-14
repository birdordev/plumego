//go:build linux || darwin

package apitest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	dbutil "github.com/birdordev/plumego/store/db"
	"github.com/birdordev/plumego/x/messaging/webhook"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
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

	const rule = "firewall_scan_correlated"
	send("PUT", "project/alert-notification-groups/site-scans", "admin",
		`{"after":0,"enabled":true,"rules":["firewall_scan_correlated"]}`, 200)
	secret := strings.Repeat("test-scan-notify-", 3)
	type notice struct {
		Rule       string `json:"rule"`
		AlertID    string `json:"alert_id"`
		Type       string `json:"type"`
		Subject    string `json:"subject_id"`
		Resolution string `json:"resolution_reason"`
	}
	events := make(chan notice, 3)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(secret), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		var event notice
		if err != nil || json.Unmarshal(msg.Body, &event) != nil || event.Rule != rule || r.Header.Get("X-Webhook-Event") != event.Type {
			t.Error("unexpected signed scan correlation notification")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		select {
		case events <- event:
		default:
			t.Error("duplicate scan correlation notifications")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	destination, err := delivery.NewDestination(delivery.Config{ID: "scan-notify", Tenant: "tenant", Project: "project",
		Endpoint: receiver.URL + "/alerts", Secret: secret, IncludeAlerts: true, AlertGroup: "site-scans"})
	if err != nil {
		t.Fatal(err)
	}
	sinks := delivery.NewStore(db)
	if err := sinks.Register(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	evaluate := func(project string) {
		t.Helper()
		err := dbutil.WithTransaction(t.Context(), db, nil, func(tx *sql.Tx) error {
			return localruntime.EvaluateFirewallCorrelationAlerts(t.Context(), tx, "tenant", project)
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	shared := strings.Repeat("a", 64)
	onlyFirst := strings.Repeat("b", 64)
	when := time.Now().UTC().Truncate(time.Second)
	observation := func(zone string, offset time.Duration, tags ...string) string {
		through := when.Add(offset)
		return workspaceJSON(t, map[string]any{"scope": zone, "from": through.Add(-time.Minute), "until": through,
			"detected": len(tags) != 0, "incomplete": false, "source_tags": tags})
	}
	assertReport := func(query string, expected int) string {
		t.Helper()
		w := send("GET", "project/firewall-scan-correlations"+query, "viewer", "", http.StatusOK)
		if strings.Contains(w.Body.String(), shared) || strings.Contains(w.Body.String(), onlyFirst) || strings.Contains(w.Body.String(), "third") {
			t.Fatal("report disclosed source tags or another project's connector")
		}
		var result struct {
			Items []struct {
				Subject        string `json:"subject"`
				ConnectorCount int    `json:"connector_count"`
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
		if expected == 0 {
			return ""
		}
		return result.Items[0].Subject
	}
	first, second, third := "project/local-connectors/first/firewall-scan",
		"project/local-connectors/second/firewall-scan", "other/local-connectors/third/firewall-scan"
	send("PUT", first, "agent2", observation("border", 0, shared), 403)
	send("PUT", first, "agent", observation("border", 0, shared, shared), 400)
	send("PUT", first, "agent", observation("border", 0, shared, onlyFirst), 200)
	send("PUT", first, "agent", observation("second-zone", 0, shared), 200)
	send("PUT", third, "agent3", observation("border", 0, shared), 200)
	assertReport("", 0)
	send("PUT", second, "agent2", observation("border", time.Second, shared), 200)
	send("PUT", second, "agent2", observation("border", 0, onlyFirst), 200)
	subject := assertReport("", 1)
	if !strings.HasPrefix(subject, "scan/") {
		t.Fatal("scan report lacks a public alert subject")
	}
	query := "?" + url.Values{"subject": {subject}}.Encode()
	assertReport(query, 1)
	assertReport("?subject=scan%2F"+strings.Repeat("0", 64), 0)
	evaluate("project")
	evaluate("project")
	evaluate("other")
	var page alerts.Page
	testsupport.DecodeProjectData(t, send("GET", "project/alerts?rule="+rule, "viewer", "", 200), &page)
	if len(page.Items) != 1 || page.Items[0].SubjectID != subject || page.Items[0].ResolvedAt != nil {
		t.Fatalf("expected one alert for the shared source: %+v", page)
	}
	send("GET", "other/firewall-scan-correlations", "viewer", "", 403)
	send("GET", "project/firewall-scan-correlations?include=source_tags", "admin", "", 400)

	send("PUT", second, "agent2", observation("border", 2*time.Second), 200)
	assertReport("", 0)
	send("PUT", second, "agent2", observation("border", 3*time.Second, shared), 200)
	assertReport("", 1)
	diagnosticExec(t, db, `UPDATE cmp_local_firewall_scan_watermarks SET observed_through=statement_timestamp()-interval '91 seconds'
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','second')`)
	assertReport(query, 0)
	evaluate("project")
	diagnosticExec(t, db, `UPDATE cmp_local_firewall_scan_watermarks SET observed_through=statement_timestamp()
		WHERE (tenant_id,project_id,connector_id)=('tenant','project','second')`)
	send("DELETE", "project/local-connectors/second", "admin", "", 200)
	assertReport(query, 0)
	evaluate("project")
	evaluate("project")
	testsupport.DecodeProjectData(t, send("GET", "project/alerts?rule="+rule+"&status=resolved", "viewer", "", 200), &page)
	if len(page.Items) != 1 || page.Items[0].SubjectID != subject || page.Items[0].ResolutionReason != "monitoring_ended" {
		t.Fatalf("resolution misrepresented missing cross-site coverage: %+v", page)
	}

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

	var pending int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='scan-notify'").Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("expected one opening and closing in the grouped outbox: %d, %v", pending, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(ctx, sinks, []delivery.Destination{destination}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.RunLane(ctx, delivery.PublisherLive) }()
	seen := make(map[string]int)
	for range 2 {
		select {
		case event := <-events:
			if event.Subject != subject || event.AlertID != page.Items[0].ID ||
				event.Type == "project.alert.resolved" && event.Resolution != "monitoring_ended" {
				t.Fatalf("webhook did not match the observable alert: %+v", event)
			}
			seen[event.Type]++
		case err := <-done:
			t.Fatalf("publisher stopped before delivering both events: %v", err)
		case <-ctx.Done():
			t.Fatal("correlation webhook timed out")
		}
	}
	if seen["project.alert.opened"] != 1 || seen["project.alert.resolved"] != 1 {
		t.Fatalf("unexpected webhook event counts: %v", seen)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
