package apitest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceWebsiteGatewayRuleLimit(t *testing.T) {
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
	const target = diagnosticsSite + "/website-traffic/protected"
	minute := time.Now().UTC().Truncate(time.Minute)
	batch := localruntime.WebsiteTrafficBatch{Format: "caddy", Cursor: localruntime.WebsiteTrafficCursor{
		File: strings.Repeat("a", 64), Offset: 1, Anchor: strings.Repeat("b", 64),
	}, Buckets: []localruntime.WebsiteTrafficBucket{{At: minute, Route: "other", Latency: [9]int64{66},
		WebsiteTrafficCounts: localruntime.WebsiteTrafficCounts{Requests: 66, ClientErrors: 66, GatewayBlocks: 66}}}}
	for i := range 66 {
		batch.RuleBlocks = append(batch.RuleBlocks, localruntime.WebsiteGatewayRuleBlock{Minute: minute, Rule: fmt.Sprintf("site/rule-%02d", i), Blocks: 1})
	}
	body := workspaceJSON(t, batch)
	send("PUT", target+"/cursor", "agent", body, 200, nil)
	send("PUT", target+"/cursor", "agent", body, 200, nil)
	next := batch
	next.After, next.Cursor.Offset = 1, 2
	next.Buckets = []localruntime.WebsiteTrafficBucket{{At: minute, Route: "other", Latency: [9]int64{3},
		WebsiteTrafficCounts: localruntime.WebsiteTrafficCounts{Requests: 3, ClientErrors: 3, GatewayBlocks: 3}}}
	next.RuleBlocks = []localruntime.WebsiteGatewayRuleBlock{
		{Minute: minute, Rule: "site/rule-63", Blocks: 2},
		{Minute: minute, Rule: "gateway/new", Blocks: 1},
	}
	send("PUT", target+"/cursor", "agent", workspaceJSON(t, next), 200, nil)

	for _, window := range []string{"1h", "90d"} {
		var result localruntime.WebsiteTrafficHistory
		send("GET", target+"?window="+window, "viewer", "", 200, &result)
		if result.Total.GatewayBlocks != 69 || result.GatewayRules == nil || len(result.GatewayRules.Items) != 20 ||
			result.GatewayRules.Items[0].Rule != "site/rule-63" || result.GatewayRules.Items[0].Blocks != 3 ||
			result.GatewayRules.Other != 47 {
			t.Fatalf("unexpected report for %s: %+v", window, result.GatewayRules)
		}
	}
	var ruleCount, blocks int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*),SUM(blocks) FROM cmp_local_website_gateway_rule_counts
		WHERE (tenant_id,project_id,connector_id,site_id)=('tenant','project','site','protected') AND daily`).Scan(&ruleCount, &blocks); err != nil ||
		ruleCount != 64 || blocks != 66 {
		t.Fatalf("rule limit or replay mismatch: %d %d %v", ruleCount, blocks, err)
	}
}
