package apitest

import (
	"net/url"
	"strings"
	"testing"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceLocalHostDiagnosticTimeline(t *testing.T) {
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
	registerDiagnosticSources(t, send)

	const host = "linux-host:00000000-0000-4000-8000-000000000001"
	const otherHost = "linux-host:00000000-0000-4000-8000-000000000002"
	report := strings.Replace(diagnosticHostReport(2, "failed"), `"id":"host"`, `"id":"`+host+`"`, 1)
	send("PUT", diagnosticsSite+"/observation", "agent", report, 200, nil)
	otherReport := strings.Replace(report, `"sequence":2`, `"sequence":1`, 1)
	send("PUT", diagnosticsConnectorList+"/other/observation", "agent2", otherReport, 200, nil)

	// Reuse the fixture's operation ledger and associate only the site operation with this host.
	diagnosticExec(t, db, `UPDATE cmp_local_operations
		SET plan=plan || jsonb_build_object('resource',$1::text,'kind','site-systemd') WHERE connector_id='site'`, host)
	diagnosticExec(t, db, `UPDATE cmp_local_operations
		SET plan=plan || jsonb_build_object('resource',$1::text) WHERE connector_id='other'`, host)
	diagnosticExec(t, db, `INSERT INTO cmp_project_alerts
		(tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ('tenant','project','linux_host_threshold','site/'||$1||'/cpu_milli','linux-host','','','cpu_milli'),
		       ('tenant','project','linux_host_threshold','site/'||$2||'/cpu_milli','linux-host','','','cpu_milli'),
		       ('tenant','project','linux_host_threshold','other/'||$1||'/cpu_milli','linux-host','','','cpu_milli'),
		       ('tenant','project','linux_host_sampling_stale','site','local-connector','','','stale')`, host, otherHost)

	query := diagnosticsRoute + "?host_resource=" + url.QueryEscape(host)
	var page localruntime.DiagnosticTimelinePage
	send("GET", query, "viewer", "", 200, &page)
	if len(page.Items) != 3 || !diagnosticContains(page, "host", "service_observed", "failed") ||
		!diagnosticContains(page, "operation", "requested", "") || !diagnosticContains(page, "alert", "opened", "") {
		t.Fatalf("expected one matching event from each layer, got %+v", page.Items)
	}
	send("GET", query+"&source=alert", "viewer", "", 200, &page)
	if len(page.Items) != 1 || page.Items[0].Subject != "site/"+host+"/cpu_milli" {
		t.Fatalf("unexpected host alert scope: %+v", page.Items)
	}
	send("GET", strings.Replace(query, "/site/", "/other/", 1)+"&source=operation", "viewer", "", 200, &page)
	if len(page.Items) != 0 {
		t.Fatalf("unrelated operations must not be attributed to a host: %+v", page.Items)
	}

	diagnosticExec(t, db, `INSERT INTO cmp_local_diagnostic_events
		SELECT 'tenant','project','site',statement_timestamp()-interval '1 minute','host',$1,
			'fixture-'||i||'.service','service_observed','active' FROM generate_series(1,55) AS fixture(i)`, host)
	send("GET", query, "viewer", "", 200, &page)
	if len(page.Items) != 50 || page.Next == "" {
		t.Fatalf("expected host cursor, got %d events", len(page.Items))
	}
	continuation := "after=" + url.QueryEscape(page.Next)
	var second localruntime.DiagnosticTimelinePage
	send("GET", query+"&"+continuation, "viewer", "", 200, &second)
	if len(second.Items) != 8 || second.Next != "" || !second.AsOf.Equal(page.AsOf) {
		t.Fatalf("unexpected host continuation length %d or anchor %v", len(second.Items), second.AsOf)
	}
	send("GET", strings.Replace(query, url.QueryEscape(host), url.QueryEscape(otherHost), 1)+"&"+continuation, "viewer", "", 400, nil)
	send("GET", diagnosticsRoute+"?"+continuation, "viewer", "", 400, nil)
	for _, extra := range []string{"&traffic_site=front", "&source=container", "&host_resource=duplicate"} {
		send("GET", query+extra, "viewer", "", 400, nil)
	}
	send("GET", diagnosticsRoute+"?host_resource=bad%2Fsubject", "viewer", "", 400, nil)
}
