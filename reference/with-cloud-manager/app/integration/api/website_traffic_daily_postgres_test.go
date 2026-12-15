package apitest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/migrations"
)

func TestAcceptanceWebsiteTrafficDailyHistory(t *testing.T) {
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
	const target = diagnosticsSite + "/website-traffic/main"
	const shadow = diagnosticsConnectorList + "/other/website-traffic/main"
	post := func(base, actor string, revision int64, records []localruntime.WebsiteTrafficBucket, rules ...localruntime.WebsiteGatewayRuleBlock) {
		t.Helper()
		batch := localruntime.WebsiteTrafficBatch{After: revision, Format: "caddy", Cursor: localruntime.WebsiteTrafficCursor{
			File: strings.Repeat("a", 64), Offset: 1 + revision, Anchor: strings.Repeat("b", 64),
		}, Buckets: records, RuleBlocks: rules}
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		send("PUT", base+"/cursor", actor, string(raw), 200, nil)
	}

	today := time.Now().UTC().Truncate(24 * time.Hour)
	late := today.Add(-time.Minute)
	slow := localruntime.WebsiteTrafficBucket{At: late, Route: "docs", WebsiteTrafficCounts: localruntime.WebsiteTrafficCounts{
		Requests: 3, ServerErrors: 2, ClientErrors: 1, GatewayBlocks: 1, BytesIn: 33, BytesOut: 66,
	}, Latency: [9]int64{0, 0, 0, 0, 0, 3}}
	fast := localruntime.WebsiteTrafficBucket{At: today, Route: "home", WebsiteTrafficCounts: localruntime.WebsiteTrafficCounts{
		Requests: 2, PageViews: 1, BytesIn: 22, BytesOut: 44,
	}, Latency: [9]int64{2}}
	first := localruntime.WebsiteGatewayRuleBlock{Minute: late, Rule: "site/preview", Blocks: 1}
	post(target, "agent", 0, []localruntime.WebsiteTrafficBucket{slow, fast}, first)
	post(target, "agent", 0, []localruntime.WebsiteTrafficBucket{slow, fast}, first)
	post(target, "agent", 1, []localruntime.WebsiteTrafficBucket{slow})
	post(shadow, "agent2", 0, []localruntime.WebsiteTrafficBucket{slow},
		localruntime.WebsiteGatewayRuleBlock{Minute: late, Rule: "gateway/restricted", Blocks: 1})
	var short localruntime.WebsiteTrafficHistory
	send("GET", target+"?window=7d", "viewer", "", 200, &short)
	if short.Total.GatewayBlocks != 2 || len(short.Routes) != 2 || short.Routes[0].GatewayBlocks != 2 || short.GatewayRules == nil ||
		len(short.GatewayRules.Items) != 1 || short.GatewayRules.Items[0].Rule != first.Rule ||
		short.GatewayRules.Items[0].Blocks != 1 || short.GatewayRules.Other != 1 {
		t.Fatalf("wrong short-window gateway block counts: %+v", short)
	}
	var filtered localruntime.WebsiteTrafficHistory
	send("GET", target+"?window=7d&route=home", "viewer", "", 200, &filtered)
	if filtered.Route != "home" || len(filtered.Items) != 1 || filtered.Total.Requests != 2 || filtered.Total.PageViews != 1 ||
		filtered.Latency.P95MS != 25 || len(filtered.Routes) != 2 || filtered.GatewayRules != nil {
		t.Fatalf("incorrect route-minute history: %+v", filtered)
	}
	send("GET", target+"?window=7d&route=home&route=docs", "viewer", "", 400, nil)
	send("GET", target+"?window=7d&route=%2Fdocs", "viewer", "", 400, nil)
	send("GET", target+"?window=7d&route=", "viewer", "", 400, nil)
	send("GET", target+"?window=7d&unknown=home", "viewer", "", 400, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_local_website_traffic_days
		(tenant_id,project_id,connector_id,site_id,day,route,requests,bytes_in,bytes_out,page_views,redirects,client_errors,server_errors,slow_requests,latency)
		SELECT 'tenant','project','site','main',(statement_timestamp() AT TIME ZONE 'UTC')::date-age,'legacy',
			amount,0,0,0,0,0,0,0,ARRAY[amount,0,0,0,0,0,0,0,0]
		FROM (VALUES (35,13),(89,7),(90,100)) fixtures(age,amount);
		DELETE FROM cmp_local_website_traffic_minutes WHERE connector_id='site' AND site_id='main'`)
	var history localruntime.WebsiteTrafficHistory
	send("GET", target+"?window=30d", "viewer", "", 200, &history)
	if history.Step != 86400 || len(history.Items) != 2 || !history.Items[0].At.Equal(today.AddDate(0, 0, -1)) ||
		!history.Items[1].At.Equal(today) || history.Items[0].Requests != 6 || history.Total.Requests != 8 ||
		history.Total.BytesIn != 88 || history.Total.BytesOut != 176 || history.Total.ServerErrors != 4 || history.Total.GatewayBlocks != 2 ||
		history.Latency.P50MS != 2500 || history.Latency.P95MS != 2500 ||
		len(history.Routes) != 2 || history.Routes[0].Name != "docs" || history.Routes[0].Requests != 6 || history.Routes[0].GatewayBlocks != 2 {
		t.Fatalf("unexpected 30-day UTC rollup: %+v", history)
	}
	send("GET", target+"?window=90d", "viewer", "", 200, &history)
	if len(history.Items) != 4 || !history.Items[0].At.Equal(today.AddDate(0, 0, -89)) || history.Total.Requests != 28 || history.Total.GatewayBlocks != 2 ||
		len(history.Routes) != 3 || history.Routes[0].Name != "legacy" || history.Routes[0].Requests != 20 ||
		history.Latency.P50MS != 25 || history.Latency.P95MS != 2500 || history.GatewayRules == nil ||
		len(history.GatewayRules.Items) != 1 || history.GatewayRules.Items[0].Rule != first.Rule ||
		history.GatewayRules.Items[0].Blocks != 1 || history.GatewayRules.Other != 1 {
		t.Fatalf("unexpected 90-day UTC rollup: %+v", history)
	}
	filtered = localruntime.WebsiteTrafficHistory{}
	send("GET", target+"?window=90d&route=docs", "viewer", "", 200, &filtered)
	if filtered.Route != "docs" || len(filtered.Items) != 1 || filtered.Total.Requests != 6 || filtered.Total.GatewayBlocks != 2 ||
		filtered.Latency.P50MS != 2500 || filtered.Latency.P95MS != 2500 || len(filtered.Routes) != 3 || filtered.GatewayRules != nil {
		t.Fatalf("incorrect archived route history: %+v", filtered)
	}
	filtered = localruntime.WebsiteTrafficHistory{}
	send("GET", shadow+"?window=30d&route=home", "viewer", "", 200, &filtered)
	if filtered.Route != "home" || len(filtered.Items) != 0 || filtered.Total.Requests != 0 || len(filtered.Routes) != 1 {
		t.Fatalf("route filter crossed the source boundary: %+v", filtered)
	}
	send("GET", strings.Replace(target, "/project/", "/restricted/", 1)+"?window=90d&route=docs", "viewer", "", 403, nil)
	send("GET", shadow+"?window=30d", "viewer", "", 200, &history)
	if history.Total.Requests != 3 || history.Total.GatewayBlocks != 1 || history.GatewayRules == nil ||
		len(history.GatewayRules.Items) != 1 || history.GatewayRules.Items[0].Rule != "gateway/restricted" ||
		history.GatewayRules.Other != 0 {
		t.Fatalf("rollup escaped its source: %+v", history)
	}
	send("GET", strings.Replace(target, "/project/", "/restricted/", 1)+"?window=90d", "viewer", "", 403, nil)
	send("GET", target+"?window=91d", "viewer", "", 400, nil)
	send("GET", target+"?window=7d", "viewer", "", 200, &history)
	if history.Total.Requests != 0 || len(history.Items) != 0 {
		t.Fatalf("short window used archived history: %+v", history)
	}

	controller := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	diagnosticExec(t, db, `INSERT INTO cmp_local_website_gateway_rule_counts
		(tenant_id,project_id,connector_id,site_id,daily,at,rule,blocks) VALUES
		('tenant','project','site','main',false,$1,'site/expired',1),
		('tenant','project','site','main',true,$2,'site/expired',1)`, today.AddDate(0, 0, -8), today.AddDate(0, 0, -90))
	diagnosticExec(t, db, `UPDATE cmp_project_alert_checks SET next_at=statement_timestamp()+CASE WHEN project_id='project'
		THEN interval '-1 second' ELSE interval '1 hour' END WHERE tenant_id='tenant'`)
	if worked, err := controller.EvaluateNext(t.Context()); err != nil || !worked {
		t.Fatalf("retention evaluation worked=%t err=%v", worked, err)
	}
	var expired int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_local_website_traffic_days WHERE requests=100`).Scan(&expired); err != nil || expired != 0 {
		t.Fatalf("expired rollups retained: count=%d err=%v", expired, err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_local_website_gateway_rule_counts WHERE rule='site/expired'`).Scan(&expired); err != nil || expired != 0 {
		t.Fatalf("expired rule counts retained: count=%d err=%v", expired, err)
	}
}

func TestAcceptanceWebsiteTrafficDailyBackfill(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	diagnosticExec(t, db, `CREATE TABLE cmp_local_connectors (tenant_id text,project_id text,connector_id text,
		PRIMARY KEY (tenant_id,project_id,connector_id));
		INSERT INTO cmp_local_connectors VALUES ('tenant','project','legacy')`)
	if err := dbschema.Apply(ctx, db, localruntime.WebsiteTrafficMigration); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	diagnosticExec(t, db, `INSERT INTO cmp_local_website_traffic_sources
		(tenant_id,project_id,connector_id,site_id,format,revision,cursor,last_seen_at)
		VALUES ('tenant','project','legacy','site','nginx',1,'{}',statement_timestamp())`)
	ingest := func(requests int) {
		t.Helper()
		value := fmt.Sprintf(`[{"at":%q,"route":"docs","requests":%d,"bytes_in":0,"bytes_out":0,"page_views":0,
			"redirects":0,"client_errors":0,"server_errors":0,"slow_requests":0,"latency":[0,0,%d,0,0,0,0,0,0]}]`,
			now.Format(time.RFC3339), requests, requests)
		diagnosticExec(t, db, migrations.LocalWebsiteTrafficApply(), "tenant", "project", "legacy", "site", value)
	}
	diagnosticExec(t, db, `INSERT INTO cmp_local_website_traffic_minutes
		(tenant_id,project_id,connector_id,site_id,minute,route,requests,bytes_in,bytes_out,page_views,redirects,client_errors,server_errors,slow_requests,latency)
		VALUES ('tenant','project','legacy','site',$1,'docs',5,0,0,0,0,0,0,0,ARRAY[0,0,5,0,0,0,0,0,0])`, now)
	for range 2 {
		if err := localruntime.MigrateWebsiteTrafficDaily(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := localruntime.MigrateWebsiteGatewayBlocks(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	ingest(4)
	diagnosticExec(t, db, "DELETE FROM cmp_local_website_traffic_minutes")
	var requests, latency, gatewayBlocks int
	err := db.QueryRowContext(ctx, "SELECT requests,latency[3] FROM cmp_local_website_traffic_days").Scan(&requests, &latency)
	if err != nil || requests != 9 || latency != 9 || gatewayBlocks != 0 {
		t.Fatalf("backfill, legacy upsert or retention mismatch: requests=%d latency=%d err=%v", requests, latency, err)
	}
}
