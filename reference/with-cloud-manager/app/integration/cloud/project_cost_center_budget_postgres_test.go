package cloudtest

import (
	"bytes"
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/billing"
)

func TestAcceptanceProjectCostCenterBudget(t *testing.T) {
	db, api := setupBillingSummary(t)
	totalPath := projectBudgetRoot + "/billing/project-budget" + projectBudgetFixtureQuery
	path := totalPath + "&center=platform"
	request := func(method, target, match, body string, status int) billing.ProjectBudget {
		t.Helper()
		response := projectBudgetResponse(t, api, method, target, summaryAdmin, match, body, status)
		var budget billing.ProjectBudget
		if status < 300 {
			testsupport.DecodeProjectData(t, response, &budget)
			if response.Header().Get("ETag") != `"`+budget.Revision+`"` {
				t.Fatalf("incorrect cost center budget ETag: %v", response.Header())
			}
		}
		return budget
	}
	for _, query := range []string{"&center=", "&center=platform&center=platform", "&center=invalid+center", "&unknown=platform"} {
		request("GET", totalPath+query, "", "", 400)
	}
	projectBudgetResponse(t, api, "POST", path, summaryViewer, "", projectBudgetFixtureBody, 403)
	request("POST", strings.Replace(path, "/finance/", "/shared/", 1), "", projectBudgetFixtureBody, 403)
	whole := request("POST", totalPath, "", strings.Replace(projectBudgetFixtureBody, `"100"`, `"1000"`, 1), 201)
	center := request("POST", path, "", projectBudgetFixtureBody, 201)
	if whole.ID == center.ID || whole.Center != "" || center.Center != "platform" || center.Revision != "1" {
		t.Fatalf("project and cost center budgets overlapped: %+v %+v", whole, center)
	}
	request("POST", path, "", projectBudgetFixtureBody, 409)
	recheck := func() []alerts.Alert {
		t.Helper()
		markProjectBudgetDue(t, db)
		runConcurrentProjectEvaluators(t, alerts.NewStore(db).WithProjectEvaluation(billing.EvaluateProjectBudgetAlerts))
		var page alerts.Page
		response := scheduleResponse(t, api, "GET", projectBudgetRoot+"/alerts?status=active", summaryAdmin, "", "", 200)
		testsupport.DecodeProjectData(t, response, &page)
		return page.Items
	}
	execBillingSummary(t, db, `INSERT INTO cmp_operation_event_sinks(sink_id,tenant_id,project_id,endpoint_hash,include_alerts)
		VALUES ('center-budget-fixture','tenant','finance',decode(repeat('32',32),'hex'),true)`)

	publishProjectBudgetFixture(t, db, "ali", "CNY", "30", 0)
	publishProjectBudgetFixture(t, db, "tc", "CNY", "50", 0)
	publishProjectBudgetFixture(t, db, "hw", "CNY", "22", 0)
	if got := request("GET", path, "", "", 200); got.State != "unavailable" || got.Spent != nil ||
		got.Accounts[0].State != "allocation_missing" || len(recheck()) != 0 {
		t.Fatalf("project bill was counted as allocated cost: %+v", got)
	}
	platform := billing.AllocationPolicy{Default: []billing.AllocationShare{{Center: "platform", Weight: 10000}}}
	other := billing.AllocationPolicy{Default: []billing.AllocationShare{{Center: "ops", Weight: 10000}}}
	unmatchedPlatform := other
	unmatchedPlatform.Rules = []billing.AllocationRule{{Resource: "different-resource", Shares: platform.Default}}
	publishCenterBudgetAllocation(t, db, "ali", 1, 0, platform)
	publishCenterBudgetAllocation(t, db, "tc", 1, 0, platform)
	publishCenterBudgetAllocation(t, db, "hw", 1, 0, other)
	if got := request("GET", path, "", "", 200); got.Accounts[1].State != "center_missing" || got.Spent != nil || len(recheck()) != 0 {
		t.Fatalf("unconfigured center was treated as zero: %+v", got)
	}
	publishCenterBudgetAllocation(t, db, "hw", 1, 1, unmatchedPlatform)
	if got := request("GET", path, "", "", 200); got.State != "warning" || got.Spent == nil || *got.Spent != "80.000000000000" ||
		got.Accounts[1].AllocationRevision != "2" || got.Accounts[1].Amount == nil || *got.Accounts[1].Amount != "0" {
		t.Fatalf("wrong observed center cost: %+v", got)
	}
	effectivePath := strings.Replace(path, "basis=billed", "basis=effective", 1)
	if got := request("POST", effectivePath, "", projectBudgetFixtureBody, 201); got.State != "unavailable" ||
		got.Accounts[0].State != "amount_missing" || got.Spent != nil {
		t.Fatalf("missing effective cost was replaced with billed cost: %+v", got)
	}
	active := recheck()
	if len(active) != 1 || active[0].Rule != "billing_budget_warning" || active[0].SubjectID != center.ID ||
		active[0].ResourceKind != "billing-cost-center-budget" {
		t.Fatalf("unexpected cost center warning: %+v", active)
	}
	alertPath := projectBudgetRoot + "/alerts/" + active[0].ID
	scheduleResponse(t, api, "GET", alertPath, summaryViewer, "", "", 403)
	var alert alerts.Alert
	testsupport.DecodeProjectData(t, scheduleResponse(t, api, "POST", alertPath+"/acknowledgement", summaryAdmin, `"1"`, "", 200), &alert)
	if alert.BudgetScope == nil || alert.BudgetScope.Center != "platform" || alert.Status != "acknowledged" {
		t.Fatalf("alert scope missing or wrong: %+v", alert)
	}

	rewriteAllocatedAmount := func(delta string) {
		t.Helper()
		execBillingSummary(t, db, `UPDATE cmp_billing_allocation_totals AS t SET billed=billed+$1::numeric
			FROM cmp_billing_allocations AS v JOIN cmp_billing_reports AS r ON r.id=v.report_id
			WHERE t.allocation_id=v.allocation_id AND (r.tenant_id,r.account_id,r.revision)=('tenant','ali',1)`, delta)
	}
	rewriteAllocatedAmount("1")
	if got := request("GET", path, "", "", 200); got.Accounts[0].State != "allocation_inconsistent" || got.Spent != nil || len(recheck()) != 1 {
		t.Fatalf("an inconsistent allocation closed the existing warning: %+v", got)
	}
	rewriteAllocatedAmount("-1")
	publishProjectBudgetFixture(t, db, "ali", "CNY", "-20", 1)
	if got := request("GET", path, "", "", 200); got.Accounts[0].State != "allocation_missing" ||
		got.Accounts[0].ReportRevision != "2" || len(recheck()) != 1 {
		t.Fatalf("version change read the old allocation or closed its warning: %+v", got)
	}
	publishCenterBudgetAllocation(t, db, "ali", 2, 0, platform)
	if got := request("GET", path, "", "", 200); got.State != "normal" || got.Spent == nil || *got.Spent != "30.000000000000" || len(recheck()) != 0 {
		t.Fatalf("reconciled refund did not resolve the warning: %+v", got)
	}
	var deliveries int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM cmp_operation_event_outbox
		WHERE sink_id='center-budget-fixture'`).Scan(&deliveries); err != nil || deliveries != 2 {
		t.Fatalf("expected one opening and one recovery: %d %v", deliveries, err)
	}
	request("PUT", path, `"2"`, projectBudgetFixtureBody, 412)
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	body := strings.Replace(projectBudgetFixtureBody, `"enabled":true`, `"enabled":false`, 1)
	var output bytes.Buffer
	args := []string{"project-budget-update", "tenant", "finance", "2026-11", "native", "CNY", "billed", "1", "--center", "platform"}
	if err := commands.RunBillingClient(t.Context(), args, server.URL, summaryAdmin, strings.NewReader(body), &output, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if got := request("GET", path, "", "", 200); got.Center != "platform" || got.Revision != "2" || got.State != "inactive" {
		t.Fatalf("CLI did not disable this budget: %+v", got)
	}
	if got := request("GET", totalPath, "", "", 200); got.ID != whole.ID || got.Revision != "1" || !got.Enabled ||
		got.Spent == nil || *got.Spent != "52.000000000000" {
		t.Fatalf("cost center configuration affected project budget: %+v", got)
	}
}

func publishCenterBudgetAllocation(t *testing.T, db *sql.DB, account string, report, revision int64, policy billing.AllocationPolicy) {
	t.Helper()
	key := billing.Key{Tenant: "tenant", Project: "finance", Account: account, Period: "2026-11", Source: billing.Native}
	if _, err := billing.NewStore(db).BuildAllocation(t.Context(), key, report, revision, policy); err != nil {
		t.Fatal(err)
	}
}
