package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/billing"
)

func TestAcceptanceProjectAllocationSummary(t *testing.T) {
	db, app := setupBillingSummary(t)
	seedBillingSummary(t, db)
	store := billing.NewStore(db)
	const route = "/v1/tenants/tenant/projects/finance/billing/allocation-summary"
	const query = "?period=2026-11&source=native&currency=CNY"
	const largeRevision = 9007199254740993
	read := func(path string) billing.ProjectAllocationSummary {
		t.Helper()
		response := scheduleResponse(t, app, http.MethodGet, path, summaryAdmin, "", "", http.StatusOK)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cost center summary is cacheable")
		}
		for _, private := range []string{"billing-private-label", "fixture-billing-profile", "outside-tc-id"} {
			if strings.Contains(response.Body.String(), private) {
				t.Fatalf("report exposed source data: %s", response.Body)
			}
		}
		var result billing.ProjectAllocationSummary
		testsupport.DecodeProjectData(t, response, &result)
		return result
	}
	key := func(account string) billing.Key {
		return billing.Key{Tenant: "tenant", Project: "finance", Account: account, Period: "2026-11", Source: billing.Native}
	}
	allocate := func(account, center string, report, revision int64) {
		t.Helper()
		policy := billing.AllocationPolicy{Default: []billing.AllocationShare{{Center: center, Weight: 10000}}}
		if _, err := store.BuildAllocation(t.Context(), key(account), report, revision, policy); err != nil {
			t.Fatalf("allocate %s/%s: %v", account, center, err)
		}
	}
	allocate("tc", "archived", 1, 0)
	allocate("tc", "superseded", largeRevision, 0)
	allocate("tc", "platform", largeRevision, 1)
	partial := read(route + query)
	if partial.Coverage.Complete || partial.Coverage.Eligible != 4 || partial.Coverage.Published != 3 ||
		partial.Coverage.WithCurrency != 2 || partial.Coverage.Allocated != 1 ||
		len(partial.Centers) != 1 || partial.Centers[0].Center != "platform" ||
		partial.Centers[0].Billed != "0.300000000002" || partial.AsOf.IsZero() {
		t.Fatalf("invalid partial allocation summary: %+v", partial)
	}
	assertAllocationAccountStates(t, partial, "missing_allocation", "missing_report", "no_currency", "allocated")
	last := partial.Accounts[3]
	if last.Report == nil || last.Report.Revision != "9007199254740993" || last.Allocation == nil || last.Allocation.Revision != "2" {
		t.Fatalf("current allocation reference lost revision precision: %+v", last)
	}

	importNative := func(account, provider, columns, rows string, expected int64) billing.Report {
		t.Helper()
		fields := billing.Columns{Account: "Account", Period: "Month", Currency: "Currency", Billed: "Billed", Effective: "Effective"}
		if provider == "huawei-ecs" {
			fields.Project = "Project"
		}
		input := "Account,Month,Currency,Billed,Effective" + columns + "\n" + rows
		report, err := store.Import(t.Context(), key(account), billing.Manifest{Provider: provider, Columns: &fields}, expected, [][]byte{[]byte(input)})
		if err != nil {
			t.Fatalf("import allocation fixture %s: %v", account, err)
		}
		return report
	}
	allocate("ali", "platform", 1, 0)
	huawei := importNative("hw", "huawei-ecs", ",Project", "10003,2026-11,CNY,2,1,project-3\n10003,2026-11,USD,3,2,project-3\n", 1)
	allocate("hw", "operations", huawei.Revision, 0)
	importNative("blank", "tencent-cvm", "", "10004,2026-11,USD,4,3\n", 0)
	complete := read(route + query)
	assertAllocationAccountStates(t, complete, "allocated", "no_currency", "allocated", "allocated")
	if !complete.Coverage.Complete || complete.Coverage.Allocated != 3 || len(complete.Centers) != 2 ||
		complete.Coverage.AllocatedSum == nil || *complete.Coverage.AllocatedSum != "2.200000000001" ||
		complete.Coverage.Reported == nil || *complete.Coverage.Reported != "2.200000000001" {
		t.Fatalf("partial or inaccurate cross-cloud allocation: %+v", complete)
	}
	if ops, platform := complete.Centers[0], complete.Centers[1]; ops.Center != "operations" || ops.Accounts != 1 ||
		ops.Effective == nil || *ops.Effective != "1.000000000000" ||
		platform.Center != "platform" || platform.Accounts != 2 || platform.Billed != "0.200000000001" || platform.Effective != nil {
		t.Fatalf("incorrect native currency, refund or amortized coverage: %+v", complete.Centers)
	}
	page := read(route + query + "&limit=1")
	next := read(route + query + "&limit=1&after_account=" + page.NextAccount + "&after_center=" + page.NextCenter)
	if page.NextAccount != "ali" || page.NextCenter != "operations" || next.NextCenter != "" ||
		len(next.Accounts) != 1 || next.Accounts[0].Account != "blank" || len(next.Centers) != 1 || next.Centers[0].Center != "platform" ||
		!reflect.DeepEqual(next.Coverage, complete.Coverage) {
		t.Fatalf("independent cursors changed scope or totals: %+v / %+v", page, next)
	}
	usd := read(route + "?period=2026-11&source=native&currency=USD&provider=huawei-ecs")
	if !usd.Coverage.Complete || len(usd.Centers) != 1 || usd.Centers[0].Billed != "3.000000000000" {
		t.Fatalf("provider or native currency filter failed: %+v", usd)
	}
	focus := read(route + "?period=2026-11&source=focus-1.0&currency=CNY&provider=alibaba-ecs")
	if focus.Coverage.Complete || len(focus.Centers) != 0 || len(focus.Accounts) != 1 || focus.Accounts[0].State != "missing_allocation" {
		t.Fatalf("native allocation leaked into FOCUS: %+v", focus)
	}

	importNative("tc", "tencent-cvm", "", "10001,2026-11,CNY,12,8\n", largeRevision)
	updated := read(route + query)
	if updated.Coverage.Complete || updated.Coverage.Allocated != 2 || updated.Accounts[3].State != "missing_allocation" ||
		updated.Accounts[3].Allocation != nil || updated.Centers[1].Billed != "-0.100000000001" {
		t.Fatalf("historical allocation included after bill revision: %+v", updated)
	}
	execBillingSummary(t, db, `UPDATE cmp_billing_allocation_totals AS t SET billed=t.billed+1
		FROM cmp_billing_allocations AS a JOIN cmp_billing_reports AS r ON r.id=a.report_id
		WHERE t.allocation_id=a.allocation_id AND (r.tenant_id,r.account_id,r.source)=('tenant','ali','native')`)
	bad := read(route + query)
	if bad.Coverage.Inconsistent != 1 || bad.Accounts[0].State != "inconsistent_allocation" || len(bad.Centers) != 1 {
		t.Fatalf("unbalanced projection entered project totals: %+v", bad)
	}
	verifyProjectAllocationAccess(t, app, route, query, read)
}

func assertAllocationAccountStates(t *testing.T, report billing.ProjectAllocationSummary, want ...string) {
	t.Helper()
	var got []string
	for _, item := range report.Accounts {
		got = append(got, item.State)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("account states %v, want %v", got, want)
	}
}

func verifyProjectAllocationAccess(t *testing.T, app http.Handler, route, query string, read func(string) billing.ProjectAllocationSummary) {
	t.Helper()
	scheduleResponse(t, app, http.MethodGet, route+query, "", "", "", http.StatusUnauthorized)
	scheduleResponse(t, app, http.MethodGet, route+query, summaryViewer, "", "", http.StatusForbidden)
	scheduleResponse(t, app, http.MethodGet, strings.Replace(route, "/tenant/", "/outside/", 1)+query, summaryAdmin, "", "", http.StatusForbidden)
	for _, invalid := range []string{"&currency=USD", "&limit=0", "&after_center=bad%2Fcenter", "&provider=aws-ec2", "&account=tc"} {
		scheduleResponse(t, app, http.MethodGet, route+query+invalid, summaryAdmin, "", "", http.StatusBadRequest)
	}
	shared := read(strings.Replace(route, "/finance/", "/shared/", 1) + query)
	if shared.Coverage.Complete || shared.Coverage.Eligible != 0 || len(shared.Centers) != 0 || len(shared.Accounts) != 0 {
		t.Fatalf("shared account disclosed allocation amounts: %+v", shared)
	}
	spec := scheduleResponse(t, app, http.MethodGet, "/openapi.json", "", "", "", http.StatusOK)
	var document openapi.Document
	if err := json.Unmarshal(spec.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	op := document.Paths["/v1/tenants/{tenant}/projects/{project}/billing/allocation-summary"].Get
	if op == nil || op.OperationID != "getProjectAllocationSummary" || len(op.Security) == 0 {
		t.Fatalf("missing authenticated OpenAPI operation: %+v", op)
	}
	server := httptest.NewTLSServer(app)
	defer server.Close()
	var output bytes.Buffer
	args := []string{"allocation-summary", "tenant", "finance", "2026-11", "native", "CNY", "--provider", "huawei-ecs", "--limit", "1"}
	if err := commands.RunBillingClient(t.Context(), args, server.URL, summaryAdmin, nil, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), `"center":"operations"`) || !strings.Contains(output.String(), `"account":"hw"`) {
		t.Fatalf("CLI did not read the allocation summary: %v %s", err, &output)
	}
}
