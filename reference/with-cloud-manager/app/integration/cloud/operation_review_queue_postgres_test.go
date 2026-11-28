package cloudtest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceProjectOperationReviewQueue(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	seedApprovalDeadlines(t, db)
	execFreshness(t, db, `INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,v.id,v.id,'Stopped',generation FROM cmp_inventory_scopes CROSS JOIN
			(VALUES ('review-first'),('review-tied'),('review-later'),('review-own')) AS v(id)
		WHERE (tenant_id,account_id,region,kind)=('lab','ali','cn-test','instance')`)
	submit := func(asset string) string {
		t.Helper()
		return submitApprovalOperation(t, handler, asset, "review-"+asset).ID
	}
	legacy, unlimited := submit("legacy"), submit("unlimited")
	execFreshness(t, db, `UPDATE cmp_instance_operations SET created_at=now()-interval '1 hour' WHERE operation_id=$1`, legacy)
	setApprovalTimeout(t, handler)
	execFreshness(t, db, `UPDATE cmp_instance_operation_budgets SET max_active=20 WHERE (tenant_id,project_id)=('lab','compute')`)
	first, tied, later := submit("review-first"), submit("review-tied"), submit("review-later")
	own, expired, approved := submit("review-own"), submit("expired"), submit("approved")
	scheduleResponse(t, handler, http.MethodPost, approvalBase+"/operations/"+approved+"/approval",
		approvalReviewer, "", `{"decision":"approve"}`, http.StatusOK)
	execFreshness(t, db, `UPDATE cmp_instance_operations SET principal_id='deadline-reviewer' WHERE operation_id=$1`, own)
	execFreshness(t, db, `UPDATE cmp_operation_approval_deadlines SET expires_at=CASE
		WHEN operation_id=$1 THEN now()-interval '1 hour'
		WHEN operation_id=$2 THEN now()+interval '2 hours' ELSE now()+interval '1 hour' END
		WHERE operation_id IN ($1,$2,$3,$4,$5)`, expired, later, first, tied, own)
	const path = approvalBase + "/operations"
	const pending = path + "?review=pending"
	for _, token := range []string{freshnessToken, approvalAdmin} {
		requireFreshnessStatus(t, freshnessRequest(t, handler, pending, token), http.StatusForbidden)
	}
	requireFreshnessStatus(t, freshnessRequest(t, handler, strings.Replace(pending, "/lab/", "/foreign/", 1), approvalReviewer), http.StatusForbidden)
	for _, q := range []string{"?review=unknown", "?review=pending&review=pending", "?review=pending&status=awaiting_approval", "?review=pending&queue_issue=anomaly"} {
		requireFreshnessStatus(t, freshnessRequest(t, handler, path+q, approvalReviewer), http.StatusBadRequest)
	}

	want := []string{first, tied, later, legacy, unlimited}
	slices.Sort(want[:2])
	read := func(target, token string) operations.OperationPage {
		t.Helper()
		res := freshnessRequest(t, handler, target, token)
		requireFreshnessStatus(t, res, http.StatusOK)
		var page operations.OperationPage
		testsupport.DecodeProjectData(t, res, &page)
		return page
	}
	initial := read(pending+"&limit=1", approvalReviewer)
	if initial.Next == "" {
		t.Fatal("urgent page did not advance")
	}
	for _, target := range []string{path + "?cursor=", pending + "&region=cn-test&cursor="} {
		requireFreshnessStatus(t, freshnessRequest(t, handler, target+url.QueryEscape(initial.Next), approvalReviewer), http.StatusBadRequest)
	}
	execFreshness(t, db, `UPDATE cmp_memberships SET role='approver' WHERE (tenant_id,project_id,principal_id)=('lab','compute','deadline-admin')`)
	requireFreshnessStatus(t, freshnessRequest(t, handler, pending+"&cursor="+url.QueryEscape(initial.Next), approvalAdmin), http.StatusBadRequest)
	assertReviewQueuePages(t, pending+"&account=ali&region=cn-test&action=start", want, read)
	if empty := read(pending+"&region=not-present", approvalReviewer); len(empty.Items) != 0 || empty.Next != "" {
		t.Fatalf("region filter did not isolate results: %+v", empty)
	}
	if all := read(path, freshnessToken); len(all.Items) != 8 {
		t.Fatalf("ordinary history hid operations: %+v", all)
	}
	assertReviewQueueCLI(t, handler, want[0])
	assertReviewQueueOpenAPI(t, handler)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='viewer' WHERE (tenant_id,project_id,principal_id)=('lab','compute','deadline-reviewer')`)
	requireFreshnessStatus(t, freshnessRequest(t, handler, pending+"&cursor="+url.QueryEscape(initial.Next), approvalReviewer), http.StatusForbidden)
}

func assertReviewQueueOpenAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	res := freshnessRequest(t, handler, "/openapi.json", "")
	requireFreshnessStatus(t, res, http.StatusOK)
	var doc openapi.Document
	if err := json.Unmarshal(res.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	operation := doc.Paths["/v1/tenants/{tenant}/projects/{project}/operations"].Get
	if operation == nil || !slices.ContainsFunc(operation.Parameters, func(parameter openapi.Param) bool {
		return parameter.In == "query" && parameter.Name == "review" && strings.Contains(parameter.Description, "approver")
	}) {
		t.Fatal("strict OpenAPI is missing the review-mode query parameter")
	}
}

func assertReviewQueuePages(t *testing.T, target string, want []string, read func(string, string) operations.OperationPage) {
	t.Helper()
	for _, size := range []string{"1", "2", "50"} {
		var ids []string
		var cursor string
		for range len(want) + 1 {
			query := target + "&limit=" + size
			if cursor != "" {
				query += "&cursor=" + url.QueryEscape(cursor)
			}
			page := read(query, approvalReviewer)
			for _, op := range page.Items {
				timed := len(ids) < 3
				if (op.ApprovalExpiresAt != nil) != timed || op.Status != "awaiting_approval" {
					t.Fatalf("unexpected review item at index %d: %+v", len(ids), op)
				}
				ids = append(ids, op.ID)
			}
			cursor = page.Next
			if cursor == "" {
				break
			}
		}
		if cursor != "" || !slices.Equal(ids, want) {
			t.Fatalf("review order for page size %s: got %v want %v", size, ids, want)
		}
	}
}

func assertReviewQueueCLI(t *testing.T, handler http.Handler, wantID string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"list", "lab", "compute", "--review", "pending", "--limit", "1"}
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, approvalReviewer, nil, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), `"id":"`+wantID+`"`) || !strings.Contains(output.String(), `"approval_expires_at"`) {
		t.Fatalf("review list CLI: %v %s", err, output.String())
	}
}
