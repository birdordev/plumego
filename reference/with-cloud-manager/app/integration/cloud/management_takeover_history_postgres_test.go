package cloudtest

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/inventory"
)

func verifyTakeoverHistory(t *testing.T, db *sql.DB, api http.Handler, queue string, outcomes map[string]string, approved, peer, snapshot, rejected string) {
	t.Helper()
	execFreshness(t, db, `UPDATE cmp_inventory_objects SET name='renamed after transfer' WHERE external_id='snap-takeover';`)
	execFreshness(t, db, `UPDATE cmp_asset_management_takeovers SET asset_name='',account_id='',region='',resource_kind='' WHERE request_id=$1`, rejected)
	execFreshness(t, db, `UPDATE cmp_asset_management_takeovers SET created_at='2024-01-01T00:00:00Z' WHERE request_id IN ($1,$2)`, approved, rejected)
	path := queue + "/history"
	read := func(query, token string) inventory.TakeoverHistoryPage {
		t.Helper()
		var page inventory.TakeoverHistoryPage
		response := scheduleResponse(t, api, "GET", path+query, token, "", "", 200)
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("takeover history response is cacheable")
		}
		testsupport.DecodeProjectData(t, response, &page)
		return page
	}
	for _, invalid := range []string{"?status=pending", "?status=approved&status=expired", "?cursor=bad", "?limit=201"} {
		scheduleResponse(t, api, "GET", path+invalid, managementReviewerToken, "", "", 400)
	}
	scheduleResponse(t, api, "GET", queue+"/"+approved+"?limit=10", managementReviewerToken, "", "", 400)
	scheduleResponse(t, api, "GET", queue+"/"+peer, inventoryAdminToken, "", "", 403)
	scheduleResponse(t, api, "GET", strings.Replace(queue, "/source/", "/dest/", 1)+"/"+snapshot, inventoryAdminToken, "", "", 403)
	scheduleResponse(t, api, "GET", strings.Replace(path, "/tenant/", "/foreign/", 1), managementReviewerToken, "", "", 403)
	scheduleResponse(t, api, "GET", path, inventoryViewerToken, "", "", 403)
	if own := read("", inventoryAdminToken); len(own.Items) != len(outcomes)-1 || slices.ContainsFunc(own.Items, func(item inventory.TakeoverRecord) bool { return item.ID == peer }) {
		t.Fatalf("administrator history contains another applicant's request: %+v", own)
	}
	page := read("?limit=1", managementReviewerToken)
	if page.Next == "" {
		t.Fatal("history omitted the next cursor")
	}
	scheduleResponse(t, api, "GET", path+"?status=approved&cursor="+url.QueryEscape(page.Next), managementReviewerToken, "", "", 400)
	scheduleResponse(t, api, "GET", queue+"?cursor="+url.QueryEscape(page.Next), managementReviewerToken, "", "", 400)
	got := map[string]inventory.TakeoverRecord{}
	var order []string
	for range len(outcomes) {
		if len(page.Items) != 1 {
			t.Fatalf("incorrect history page size: %+v", page)
		}
		item := page.Items[0]
		if _, duplicate := got[item.ID]; duplicate || item.Status != outcomes[item.ID] {
			t.Fatalf("unexpected historical state: %+v", item)
		}
		got[item.ID] = item
		order = append(order, item.ID)
		if page.Next == "" {
			break
		}
		page = read("?limit=1&cursor="+url.QueryEscape(page.Next), managementReviewerToken)
	}
	wantLast := []string{approved, rejected}
	slices.Sort(wantLast)
	slices.Reverse(wantLast)
	if len(order) != len(outcomes) || !slices.Equal(order[len(order)-2:], wantLast) {
		t.Fatalf("history order or tie-break is incorrect: %v", order)
	}
	if item := got[approved]; item.Reviewer != "takeover-reviewer" || item.ReviewedAt == nil {
		t.Fatalf("approval history omitted its decision maker or time: %+v", item)
	}
	if item := got[snapshot]; item.Name != "snap-takeover" || item.Region != "ap-guangzhou" || item.Reviewer != "" {
		t.Fatalf("history exposed changes made after asset transfer: %+v", item)
	}
	if legacy := read("?status=rejected&kind=cache-instance&account=tc", managementReviewerToken); len(legacy.Items) != 1 ||
		legacy.Items[0].ID != rejected || legacy.Items[0].Name != "" || legacy.Items[0].Region != "ap-guangzhou" || legacy.Items[0].ReviewedAt == nil {
		t.Fatalf("could not retrieve legacy request coordinates from the original audit: %+v", legacy)
	}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	for _, sample := range []struct {
		args     []string
		contains string
	}{
		{[]string{"takeover-get", "tenant", "source", snapshot}, `"status":"stale"`},
		{[]string{"takeover-history", "tenant", "source", "--status", "approved"}, approved},
	} {
		var output bytes.Buffer
		if err := commands.RunManagementTakeoverClient(t.Context(), sample.args, server.URL, managementReviewerToken, nil, &output, server.Client().Transport); err != nil ||
			!strings.Contains(output.String(), sample.contains) || strings.Contains(output.String(), "renamed after transfer") {
			t.Fatalf("CLI could not read scoped takeover history: %v %s", err, output.String())
		}
	}
}
