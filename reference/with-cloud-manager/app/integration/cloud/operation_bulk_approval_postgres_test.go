package cloudtest

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
)

const batchReviewURL = approvalBase + "/" + operationhttp.OperationApprovalBatchesPath

func TestAcceptanceOperationReviewBatch(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	seedApprovalDeadlines(t, db)
	setApprovalTimeout(t, handler)
	first := submitApprovalOperation(t, handler, "legacy", "approval-batch-first")
	second := submitApprovalOperation(t, handler, "later", "approval-batch-second")
	last := submitApprovalOperation(t, handler, "approved", "approval-batch-third")
	execFreshness(t, db, `UPDATE cmp_operation_approval_deadlines SET expires_at=now()+interval '5 minutes'`)
	items := []operations.BatchApprovalItem{batchReviewItem(first), batchReviewItem(second)}
	// Force the item with a changed snapshot to follow a valid item in lock order.
	slices.SortFunc(items, func(a, b operations.BatchApprovalItem) int { return cmp.Compare(b.ID, a.ID) })
	input := operations.BatchApprovalInput{Decision: "approve", Items: items}
	const key = "fixture-atomic-approval"
	request := func(method, path, token, key string, input operations.BatchApprovalInput) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if method == http.MethodPost {
			var err error
			body, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, status int, detail string) {
		t.Helper()
		requireFreshnessStatus(t, w, status)
		if detail != "" && !strings.Contains(w.Body.String(), detail) {
			t.Fatalf("expected %q in %s", detail, w.Body)
		}
	}
	assertCounts := func(wantApprovals, wantTasks, wantReceipts int) {
		t.Helper()
		var approvals, tasks, receipts int
		if err := db.QueryRowContext(t.Context(), `SELECT
			(SELECT count(*) FROM cmp_instance_operation_approvals),
			(SELECT count(*) FROM cmp_operation_tasks),
			(SELECT count(*) FROM cmp_operation_approval_batches)`).Scan(&approvals, &tasks, &receipts); err != nil ||
			approvals != wantApprovals || tasks != wantTasks || receipts != wantReceipts {
			t.Fatalf("approval writes: approvals=%d tasks=%d receipts=%d err=%v", approvals, tasks, receipts, err)
		}
	}
	post := func(token, key string, input operations.BatchApprovalInput) *httptest.ResponseRecorder {
		return request(http.MethodPost, batchReviewURL, token, key, input)
	}
	bad := operations.BatchApprovalInput{Decision: "approve", Items: []operations.BatchApprovalItem{items[1], {ID: "zz-outside", ObservedAt: first.CreatedAt}}}
	expect(post(freshnessToken, key, input), 403, "")
	expect(request(http.MethodPost, strings.Replace(batchReviewURL, "/lab/", "/foreign/", 1), approvalReviewer, key, input), 403, "")
	expect(post(approvalReviewer, key, bad), 403, `"index":1`)
	assertCounts(0, 0, 0)

	stale := operations.BatchApprovalInput{Decision: "approve", Items: slices.Clone(items)}
	stale.Items[0].ObservedAt = stale.Items[0].ObservedAt.AddDate(0, 0, -1)
	expect(post(approvalReviewer, key, stale), 412, `"index":0`)
	assertCounts(0, 0, 0)
	execFreshness(t, db, `UPDATE cmp_operation_approval_deadlines SET expires_at=now()-interval '1 minute' WHERE operation_id=$1`, items[0].ID)
	expect(post(approvalReviewer, key, input), 409, `"reason":"approval_expired"`)
	expect(post(approvalReviewer, key, operations.BatchApprovalInput{Decision: "reject", Items: items}), 409, `"reason":"approval_expired"`)
	assertCounts(0, 0, 0)
	execFreshness(t, db, `UPDATE cmp_operation_approval_deadlines SET expires_at=now()+interval '5 minutes' WHERE operation_id=$1`, items[0].ID)
	bad.Items[1] = bad.Items[0]
	expect(post(approvalReviewer, key, bad), 400, `"index":1`)

	var firstReply, replay *httptest.ResponseRecorder
	var concurrent sync.WaitGroup
	concurrent.Go(func() { firstReply = post(approvalReviewer, key, input) })
	concurrent.Go(func() { replay = post(approvalReviewer, key, input) })
	concurrent.Wait()
	expect(firstReply, 200, "")
	expect(replay, 200, "")
	if firstReply.Body.String() != replay.Body.String() {
		t.Fatal("concurrent identical submissions returned different receipts")
	}
	var receipt operations.BatchApprovalReceipt
	testsupport.DecodeProjectData(t, firstReply, &receipt)
	if len(receipt.Items) != len(items) || receipt.Items[0].ID != items[0].ID || receipt.Items[1].ID != items[1].ID || receipt.Items[0].Status != "queued" {
		t.Fatalf("receipt did not preserve submission order: %+v", receipt)
	}
	expect(post(approvalReviewer, "another-key", input), 412, "")
	expect(post(approvalReviewer, key, operations.BatchApprovalInput{Decision: "reject", Items: items}), 409, "")
	assertBatchReviewCLI(t, handler, last, key, receipt.ID)
	assertBatchReviewOpenAPI(t, handler)
	lookup := batchReviewURL + "/" + operationhttp.AdmissionReceiptPath
	execFreshness(t, db, `UPDATE cmp_memberships SET role='approver' WHERE (tenant_id,project_id,principal_id)=('lab','compute','deadline-admin')`)
	expect(request(http.MethodGet, lookup, approvalAdmin, key, input), 404, "")
	execFreshness(t, db, `UPDATE cmp_memberships SET active=false WHERE (tenant_id,project_id,principal_id)=('lab','compute','deadline-reviewer')`)
	expect(request(http.MethodGet, lookup, approvalReviewer, key, input), 403, "")
	assertCounts(3, 2, 2)
}

func assertBatchReviewOpenAPI(t *testing.T, handler http.Handler) {
	t.Helper()
	w := freshnessRequest(t, handler, "/openapi.json", "")
	requireFreshnessStatus(t, w, http.StatusOK)
	var doc openapi.Document
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	const path = "/v1/tenants/{tenant}/projects/{project}/operation-approval-batches"
	post, get := doc.Paths[path].Post, doc.Paths[path+"/by-idempotency-key"].Get
	if post == nil || post.RequestBody == nil || !post.RequestBody.Required || get == nil {
		t.Fatal("batch review and receipt lookup are missing from OpenAPI")
	}
	for _, status := range []string{"200", "400", "401", "403", "409", "412", "413", "415", "503"} {
		if _, ok := post.Responses[status]; !ok {
			t.Errorf("batch review OpenAPI is missing status %s", status)
		}
	}
}

func batchReviewItem(op operations.Operation) operations.BatchApprovalItem {
	stamp := op.CreatedAt
	if op.UpdatedAt != nil {
		stamp = *op.UpdatedAt
	}
	return operations.BatchApprovalItem{ID: op.ID, ObservedAt: stamp}
}

func assertBatchReviewCLI(t *testing.T, handler http.Handler, pending operations.Operation, key, id string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"get-review-batch-receipt", "lab", "compute", "--idempotency-key", key}
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, approvalReviewer, nil, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), id) {
		t.Fatalf("review receipt CLI: %v %s", err, &output)
	}
	body, err := json.Marshal(operations.BatchApprovalInput{Decision: "reject", Items: []operations.BatchApprovalItem{batchReviewItem(pending)}})
	if err != nil {
		t.Fatal(err)
	}
	output.Reset()
	args = []string{"review-batch", "lab", "compute", "--idempotency-key", "fixture-reject-batch"}
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, approvalReviewer, bytes.NewReader(body), &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), `"status":"failed"`) || !strings.Contains(output.String(), pending.ID) {
		t.Fatalf("review reject CLI: %v %s", err, &output)
	}
}
