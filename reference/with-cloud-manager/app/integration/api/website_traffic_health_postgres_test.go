package apitest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWebsiteTrafficSourceHealth(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	actors := seedDiagnostics(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)
	send("PUT", diagnosticsSite+"/observation", "agent", `{"sequence":1}`, 200, nil)
	const source = diagnosticsSite + "/website-traffic/quiet"
	const rule = "website_traffic_source_unhealthy"
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-20 * time.Second)
	body := func(at time.Time, readable bool) string {
		return fmt.Sprintf(`{"at":%q,"format":"nginx","readable":%t}`, at.Format(time.RFC3339Nano), readable)
	}
	send("PUT", source+"/health", "viewer", body(at, true), 403, nil)
	send("PUT", source+"/health", "agent2", body(at, true), 403, nil)
	send("PUT", source+"/health", "agent", fmt.Sprintf(`{"at":%q,"format":"nginx"}`, at.Format(time.RFC3339Nano)), 400, nil)
	var site localruntime.WebsiteTrafficSite
	send("PUT", source+"/health", "agent", body(at, true), 200, &site)
	if site.Health != "current" || site.CursorReady || site.HealthAt == nil || !site.HealthAt.Equal(at) {
		t.Fatalf("unexpected new quiet site: %+v", site)
	}
	send("PUT", source+"/health", "agent", body(at, true), 200, nil)
	send("PUT", source+"/health", "agent", body(at, false), 409, nil)
	send("PUT", source+"/health", "agent", body(at.Add(-time.Second), true), 409, nil)
	cursor := fmt.Sprintf(`{"after":0,"format":"nginx","cursor":{"file":%q,"offset":0},"buckets":[]}`, strings.Repeat("a", 64))
	send("PUT", source+"/cursor", "agent", cursor, 200, nil)
	send("PUT", source+"/cursor", "agent", cursor, 200, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('website-health-test','tenant','project',decode(repeat('1122',16),'hex'),true);
		UPDATE cmp_local_website_traffic_sources SET last_seen_at=statement_timestamp()-interval '8 days' WHERE site_id='quiet'`)
	send("PUT", diagnosticsSite+"/website-traffic/new-site/health", "agent", body(at, true), 200, nil)
	var history localruntime.WebsiteTrafficHistory
	send("GET", source+"?window=1h", "viewer", "", 200, &history)
	if history.Site.Health != "current" || !history.Site.CursorReady || len(history.Items) != 0 || history.Total.Requests != 0 {
		t.Fatalf("idle access log was mistaken for unavailable: %+v", history)
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(count int, status, trigger, reason string) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
			THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("website alert evaluation worked=%t err=%v", worked, err)
		}
		var page alerts.Page
		send("GET", "/v1/tenants/tenant/projects/project/alerts?rule="+rule+"&status=all", "viewer", "", 200, &page)
		if len(page.Items) != count {
			t.Fatalf("unexpected alerts: %+v", page.Items)
		}
		if count != 0 {
			first := page.Items[0]
			if first.Status != status || first.SourceStatus != trigger || first.ResolutionReason != reason ||
				first.SubjectID != "site/quiet" {
				t.Fatalf("unexpected website alert: %+v", first)
			}
		}
	}
	evaluate(0, "", "", "")
	send("PUT", source+"/health", "agent", body(at.Add(time.Second), false), 200, nil)
	evaluate(0, "", "", "")
	diagnosticExec(t, db, `UPDATE cmp_local_website_traffic_sources SET unavailable_since=statement_timestamp()-interval '100 seconds'
		WHERE site_id='quiet'`)
	send("PUT", source+"/health", "agent", body(at.Add(2*time.Second), false), 200, nil)
	evaluate(1, "open", "unavailable", "")
	evaluate(1, "open", "unavailable", "")
	send("PUT", source+"/health", "agent", body(at.Add(3*time.Second), true), 200, nil)
	evaluate(1, "resolved", "unavailable", "aligned")
	var events localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=website", "viewer", "", 200, &events)
	want := []struct{ site, code, state string }{
		{"quiet", "website_log_recovered", "current"},
		{"quiet", "website_log_unavailable", "unavailable"},
		{"quiet", "website_log_observed", "current"},
		{"new-site", "website_log_observed", "current"},
	}
	if len(events.Items) != len(want) {
		t.Fatalf("unexpected website transitions: %+v", events.Items)
	}
	for i, event := range events.Items {
		if event.Subject != want[i].site || event.Code != want[i].code || event.State != want[i].state ||
			event.Source != "website" || event.Context != "nginx" {
			t.Fatalf("website transition %d: %+v", i, event)
		}
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=website", "viewer", "", 200, &events)
	if len(events.Items) != 0 {
		t.Fatalf("website observations escaped their connector: %+v", events.Items)
	}

	diagnosticExec(t, db, `ALTER TABLE cmp_local_diagnostic_events ADD CONSTRAINT test_reject_website_unavailable
		CHECK (code <> 'website_log_unavailable') NOT VALID`)
	send("PUT", source+"/health", "agent", body(at.Add(4*time.Second), false), 503, nil)
	send("GET", source+"?window=1h", "viewer", "", 200, &history)
	if history.Site.Health != "current" || history.Site.HealthAt == nil || !history.Site.HealthAt.Equal(at.Add(3*time.Second)) {
		t.Fatalf("failed event insertion changed the checkpoint: %+v", history.Site)
	}
	diagnosticExec(t, db, `UPDATE cmp_local_website_traffic_sources SET health_at=statement_timestamp()-interval '130 seconds'
		WHERE site_id='quiet'`)
	evaluate(2, "open", "stale", "")
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	evaluate(2, "resolved", "stale", "monitoring_ended")
	send("PUT", source+"/health", "agent", body(at.Add(4*time.Second), true), 403, nil)

	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &events)
	if len(events.Items) != 4 {
		t.Fatalf("expected four site alert transitions: %+v", events)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=alert", "viewer", "", 200, &events)
	if len(events.Items) != 0 {
		t.Fatalf("site events escaped their connector: %+v", events.Items)
	}
	var opened, resolved int
	err = db.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved') FROM cmp_operation_event_outbox WHERE sink_id='website-health-test'`).
		Scan(&opened, &resolved)
	if err != nil || opened != 2 || resolved != 2 {
		t.Fatalf("website source notices opened=%d resolved=%d err=%v", opened, resolved, err)
	}
}
