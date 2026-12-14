package apitest

import (
	"fmt"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLocalMonitorFreshness(t *testing.T) {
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
	const offline = "local_connector_offline"
	const stale = "linux_host_sampling_stale"
	const alertsURL = "/v1/tenants/tenant/projects/project/alerts?status=all&rule="
	diagnosticExec(t, db, `INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('freshness-test','tenant','project',decode(repeat('1122',16),'hex'),true);
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','restricted-agent','service','test','restricted-agent');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','restricted','restricted-agent','viewer');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id) VALUES ('tenant','restricted','restricted-agent');
		INSERT INTO cmp_local_connectors (tenant_id,project_id,connector_id,agent_id,last_seen_at,sequence,report_digest)
		VALUES ('tenant','restricted','site','restricted-agent',statement_timestamp()-interval '10 minutes',1,decode('01','hex'))`)
	type outcomes struct{ active, aligned, ended int }
	read := func(rule string, want outcomes) {
		t.Helper()
		var page alerts.Page
		send("GET", alertsURL+rule, "viewer", "", 200, &page)
		var got outcomes
		for _, event := range page.Items {
			if event.SubjectID != "site" || event.Rule != rule || event.ResourceKind != "local-connector" {
				t.Fatalf("unexpected scoped alert: %+v", event)
			}
			switch {
			case event.Status == "open":
				got.active++
			case event.ResolutionReason == "aligned":
				got.aligned++
			case event.ResolutionReason == "monitoring_ended":
				got.ended++
			default:
				t.Fatalf("unexpected resolution: %+v", event)
			}
		}
		if got != want {
			t.Fatalf("%s got %+v, want %+v", rule, got, want)
		}
	}
	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func(connector, host outcomes) {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_project_alert_checks
			SET next_at=CASE project_id WHEN 'project' THEN statement_timestamp()-interval '1 second'
				ELSE statement_timestamp()+interval '1 hour' END
			WHERE tenant_id='tenant'`)
		if worked, err := controller.EvaluateNext(ctx); err != nil || !worked {
			t.Fatalf("project alert evaluation: worked=%t err=%v", worked, err)
		}
		read(offline, connector)
		read(stale, host)
	}
	publish := func(sequence int) {
		t.Helper()
		report := fmt.Sprintf(`{"sequence":%d,"resources":[{"id":"host","name":"host","kind":"linux-host","state":"running",
			"utilization":{"source":"linux-proc","measured_at":%q,"window_ms":1000}}]}`, sequence, time.Now().UTC().Format(time.RFC3339Nano))
		send("PUT", diagnosticsSite+"/observation", "agent", report, 200, nil)
	}
	expireHeartbeat := func() {
		t.Helper()
		diagnosticExec(t, db, `UPDATE cmp_local_connectors SET last_seen_at=statement_timestamp()-interval '100 seconds'
			WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`)
	}
	expireSample := func() {
		t.Helper()
		diagnosticExec(t, db, `DELETE FROM cmp_local_host_samples
			WHERE (tenant_id,project_id,connector_id)=('tenant','project','site') AND minute < (
				SELECT max(minute) FROM cmp_local_host_samples WHERE (tenant_id,project_id,connector_id)=('tenant','project','site'));
			UPDATE cmp_local_host_samples
			SET minute=date_trunc('minute',statement_timestamp())-interval '6 minutes',measured_at=statement_timestamp()-interval '6 minutes'
			WHERE (tenant_id,project_id,connector_id)=('tenant','project','site')`)
	}

	evaluate(outcomes{}, outcomes{})
	publish(1)
	expireSample()
	expireHeartbeat()
	evaluate(outcomes{active: 1}, outcomes{})
	evaluate(outcomes{active: 1}, outcomes{})
	send("PUT", diagnosticsSite+"/observation", "agent", `{"sequence":2}`, 200, nil)
	evaluate(outcomes{aligned: 1}, outcomes{active: 1})
	expireHeartbeat()
	evaluate(outcomes{active: 1, aligned: 1}, outcomes{active: 1})
	publish(3)
	evaluate(outcomes{aligned: 2}, outcomes{aligned: 1})
	expireSample()
	evaluate(outcomes{aligned: 2}, outcomes{active: 1, aligned: 1})
	send("PUT", diagnosticsSite+"/observation", "agent", `{"sequence":4,"resources":[]}`, 200, nil)
	evaluate(outcomes{aligned: 2}, outcomes{aligned: 1, ended: 1})
	publish(5)
	expireSample()
	evaluate(outcomes{aligned: 2}, outcomes{active: 1, aligned: 1, ended: 1})
	expireHeartbeat()
	evaluate(outcomes{active: 1, aligned: 2}, outcomes{active: 1, aligned: 1, ended: 1})
	send("DELETE", diagnosticsSite, "admin", "", 200, nil)
	evaluate(outcomes{aligned: 2, ended: 1}, outcomes{aligned: 1, ended: 2})

	var page localruntime.DiagnosticTimelinePage
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &page)
	if len(page.Items) != 12 {
		t.Fatalf("want six openings and six closures, got %+v", page.Items)
	}
	for _, event := range page.Items {
		if event.Subject != "site" || event.Context != offline && event.Context != stale {
			t.Fatalf("unrelated alert in diagnostic timeline: %+v", event)
		}
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?source=alert", "viewer", "", 200, &page)
	if len(page.Items) != 0 {
		t.Fatalf("alerts escaped the affected connector: %+v", page.Items)
	}
	var restricted, opened, resolved int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM cmp_project_alerts WHERE project_id='restricted'),
		count(*) FILTER (WHERE event_type='project.alert.opened'),
		count(*) FILTER (WHERE event_type='project.alert.resolved')
		FROM cmp_operation_event_outbox WHERE sink_id='freshness-test'`).Scan(&restricted, &opened, &resolved); err != nil ||
		restricted != 0 || opened != 6 || resolved != 6 {
		t.Fatalf("unexpected effects: restricted=%d opened=%d resolved=%d err=%v", restricted, opened, resolved, err)
	}
}
