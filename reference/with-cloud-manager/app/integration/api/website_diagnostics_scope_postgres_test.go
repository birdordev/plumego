package apitest

import (
	"net/url"
	"testing"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWebsiteDiagnosticScope(t *testing.T) {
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
	send("POST", diagnosticsConnectorList, "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	send("POST", diagnosticsConnectorList, "admin", `{"id":"other","agent":"agent2"}`, 201, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_local_diagnostic_events
		(tenant_id,project_id,connector_id,at,source,subject,context,code,state)
		SELECT 'tenant','project','site',statement_timestamp()-n*interval '1 second',
		       'website','shop','nginx','website_log_observed','current' FROM generate_series(1,51) n;
		INSERT INTO cmp_local_diagnostic_events
		(tenant_id,project_id,connector_id,at,source,subject,context,code,state)
		VALUES ('tenant','project','site',statement_timestamp(),'website','shop-other','nginx','website_log_observed','current'),
		       ('tenant','project','other',statement_timestamp(),'website','shop','nginx','website_log_observed','current');
		INSERT INTO cmp_project_alerts (tenant_id,project_id,rule,subject_id,resource_kind,account_id,region,source_status)
		VALUES ('tenant','project','website_traffic_threshold','site/shop/server_error_rate','website-traffic','','','server_error_rate'),
		       ('tenant','project','website_traffic_source_unhealthy','site/shop','website-traffic','','','unavailable'),
		       ('tenant','project','website_traffic_source_unhealthy','site/shop-other','website-traffic','','','unavailable'),
		       ('tenant','project','website_tls_health','site/shop/www.example.test','website-certificate','','','expires_soon');`)

	const path = diagnosticsRoute + "?traffic_site=shop"
	var first, second localruntime.DiagnosticTimelinePage
	send("GET", path, "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatalf("unexpected first page: items=%d next=%q", len(first.Items), first.Next)
	}
	after := "&after=" + url.QueryEscape(first.Next)
	send("GET", path+after, "viewer", "", 200, &second)
	if len(second.Items) != 3 || second.Next != "" || !second.AsOf.Equal(first.AsOf) {
		t.Fatalf("unexpected second page: %+v", second)
	}
	websites, trafficAlerts := 0, 0
	for _, event := range append(first.Items, second.Items...) {
		switch {
		case event.Source == "website" && event.Subject == "shop":
			websites++
		case event.Source == "alert" && event.Context == "website_traffic_threshold" && event.Subject == "site/shop/server_error_rate":
			trafficAlerts++
		case event.Source == "alert" && event.Context == "website_traffic_source_unhealthy" && event.Subject == "site/shop":
			trafficAlerts++
		default:
			t.Fatalf("event escaped website scope: %+v", event)
		}
	}
	if websites != 51 || trafficAlerts != 2 || !first.Items[49].At.After(second.Items[0].At) {
		t.Fatalf("unexpected site chronology: website=%d alerts=%d", websites, trafficAlerts)
	}
	send("GET", path+"&source=alert", "viewer", "", 200, &second)
	if len(second.Items) != 2 {
		t.Fatalf("unexpected traffic alerts: %+v", second.Items)
	}
	send("GET", diagnosticsRoute+"?source=alert", "viewer", "", 200, &second)
	if !diagnosticContains(second, "alert", "opened", "") || len(second.Items) != 4 {
		t.Fatalf("connector alerts were filtered: %+v", second.Items)
	}
	for _, query := range []string{
		"?traffic_site=shop-other" + after, "?traffic_site=shop&source=website" + after,
		"?traffic_site=shop&source=host", "?traffic_site=shop%2Fother", "?traffic_site=shop&traffic_site=shop-other",
	} {
		send("GET", diagnosticsRoute+query, "viewer", "", 400, nil)
	}
	send("GET", diagnosticsConnectorList+"/other/diagnostics?traffic_site=shop", "viewer", "", 200, &second)
	if len(second.Items) != 1 || second.Items[0].Source != "website" {
		t.Fatalf("site filter escaped its connector: %+v", second.Items)
	}
}
