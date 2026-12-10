package apitest

import (
	"database/sql"
	"fmt"
	"testing"

	"with-cloud-manager/app/localruntime"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

func assertWebsiteTrafficRules(t *testing.T, db *sql.DB, connector string, send func(string, string, string, string, int, any) string) {
	t.Helper()
	const scope = "/v1/tenants/tenant/projects/project"
	const alertsURL = scope + "/alerts?rule=website_traffic_threshold&status=all"
	path := connector + "/website-traffic/nginx/rules"
	ruleURL := path + "/server_error_rate"
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	evaluate := func() []alerts.Alert {
		t.Helper()
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := alertservice.EvaluateProjectAlerts(t.Context(), tx, "tenant", "project"); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		var page alerts.Page
		send("GET", alertsURL, "viewer", "", 200, &page)
		return page.Items
	}
	exec(`INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('traffic-test','tenant','project',decode(repeat('1122',16),'hex'),true);
		UPDATE cmp_local_website_traffic_minutes SET minute=date_trunc('minute',statement_timestamp())-interval '3 minutes'
		WHERE (tenant_id,project_id,connector_id,site_id)=('tenant','project','mac','nginx');`)
	input := func(after, minimum, threshold int, enabled bool) string {
		return fmt.Sprintf(`{"after":%d,"enabled":%t,"window_minutes":10,"minimum_requests":%d,"threshold_bp":%d}`, after, enabled, minimum, threshold)
	}
	var rule localruntime.WebsiteTrafficRule
	send("GET", path, "outsider", "", 403, nil)
	send("PUT", ruleURL, "viewer", input(0, 5, 5000, true), 403, nil)
	send("PUT", ruleURL, "admin", input(0, 5, 0, true), 400, nil)
	send("PUT", ruleURL, "admin", input(7, 5, 5000, true), 409, nil)
	send("PUT", ruleURL, "admin", input(0, 5, 5000, true), 200, &rule)
	if rule.Revision != 1 || !rule.Enabled || rule.Metric != "server_error_rate" {
		t.Fatalf("unexpected rule: %+v", rule)
	}
	var list struct {
		Items []localruntime.WebsiteTrafficRule `json:"items"`
	}
	send("GET", path, "viewer", "", 200, &list)
	if len(list.Items) != 1 || list.Items[0].Revision != 1 {
		t.Fatalf("unexpected website traffic rules: %+v", list)
	}
	send("PUT", ruleURL, "admin", input(0, 4, 5000, true), 409, nil)
	if items := evaluate(); len(items) != 0 {
		t.Fatalf("opened with insufficient samples: %+v", items)
	}

	send("PUT", ruleURL, "admin", input(1, 4, 5000, true), 200, &rule)
	var active string
	for range 2 {
		items := evaluate()
		if len(items) != 1 || items[0].Status != "open" || items[0].SubjectID != "mac/nginx/server_error_rate" ||
			items[0].SourceStatus != "server_error_rate" || items[0].Revision != 1 || active != "" && active != items[0].ID {
			t.Fatalf("wrong website threshold alert: %+v", items)
		}
		active = items[0].ID
	}
	send("PUT", ruleURL, "admin", input(2, 5, 5000, true), 200, nil)
	if items := evaluate(); len(items) != 1 || items[0].Status != "open" {
		t.Fatalf("insufficient data falsely resolved alert: %+v", items)
	}
	send("PUT", ruleURL, "admin", input(3, 4, 5001, true), 200, nil)
	if items := evaluate(); len(items) != 1 || items[0].ResolutionReason != "aligned" {
		t.Fatalf("website threshold recovery missing: %+v", items)
	}
	send("PUT", ruleURL, "admin", input(4, 4, 5000, true), 200, nil)
	if items := evaluate(); len(items) != 2 || items[0].Status != "open" {
		t.Fatalf("website alert did not reopen: %+v", items)
	}
	send("PUT", ruleURL, "admin", input(5, 4, 5000, false), 200, nil)
	if items := evaluate(); len(items) != 2 || items[0].ResolutionReason != "monitoring_ended" {
		t.Fatalf("disabled rule stayed open: %+v", items)
	}
	var opened, resolved int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FILTER (WHERE o.event_type='project.alert.opened'),
		count(*) FILTER (WHERE o.event_type='project.alert.resolved')
		FROM cmp_operation_event_outbox o JOIN cmp_project_alerts a USING (alert_id)
		WHERE o.sink_id='traffic-test' AND a.rule='website_traffic_threshold'`).Scan(&opened, &resolved); err != nil ||
		opened != 2 || resolved != 2 {
		t.Fatalf("expected one notification for each open/close: opened=%d resolved=%d %v", opened, resolved, err)
	}
}
