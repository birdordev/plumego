package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceProjectOperationCancellation(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	seedPowerDrift(t, db)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='operator' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
			('lab','cancel-admin','service','fixture','cancel-admin'),('lab','other-operator','service','fixture','other-operator'),
			('lab','cancel-reviewer','service','fixture','cancel-reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
			('lab','compute','cancel-admin','admin'),('lab','compute','other-operator','operator'),
			('lab','compute','cancel-reviewer','approver');
		INSERT INTO cmp_instance_operation_budgets (tenant_id,project_id,max_active) VALUES ('lab','compute',1);
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash)
			VALUES ('cancel-audit','lab','compute',decode(repeat('25',32),'hex'))`)
	tokens := make(map[string]string)
	for _, principal := range []string{"cancel-admin", "other-operator", "cancel-reviewer"} {
		token := "fixture-operation-cancellation-token-" + principal
		hash := sha256.Sum256([]byte(token))
		execFreshness(t, db, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'lab',$2,now()+interval '5 minutes')`, hash[:], principal)
		tokens[principal] = token
	}

	const base = "/v1/tenants/lab/projects/compute"
	const correction = base + "/instances/power-correction"
	var input operations.PowerCorrectionInput
	input.Account, input.Region, input.AssetID, input.DesiredState, input.DesiredRevision = "ali", "cn-test", "shared-id", "running", 1
	if err := db.QueryRowContext(t.Context(), `SELECT o.observed_at FROM cmp_inventory_objects AS o JOIN cmp_inventory_scopes AS s USING (scope_id)
		WHERE (s.tenant_id,s.account_id,s.region,o.external_id)=('lab','ali','cn-test','shared-id')`).Scan(&input.ObservedAt); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(key string, code int) operations.Operation {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, correction, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+freshnessToken)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("If-Match", `"1"`)
		req.Header.Set("Idempotency-Key", key)
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		requireFreshnessStatus(t, res, code)
		var op operations.Operation
		if code == http.StatusAccepted {
			testsupport.DecodeProjectData(t, res, &op)
		}
		return op
	}
	first := submit("first-correction", http.StatusAccepted)
	firstPath := base + "/operations/" + first.ID
	cancel := firstPath + "/cancellation"
	opFor := func(path, token string) operations.Operation {
		t.Helper()
		res := freshnessRequest(t, handler, path, token)
		requireFreshnessStatus(t, res, http.StatusOK)
		var op operations.Operation
		testsupport.DecodeProjectData(t, res, &op)
		return op
	}
	if !opFor(firstPath, freshnessToken).CanCancelBeforeDispatch ||
		!opFor(firstPath, tokens["cancel-admin"]).CanCancelBeforeDispatch ||
		opFor(firstPath, tokens["other-operator"]).CanCancelBeforeDispatch {
		t.Fatal("cancellation capability used a different permission from the write path")
	}
	scheduleResponse(t, handler, http.MethodPost, cancel, tokens["other-operator"], "", "{}", http.StatusForbidden)
	scheduleResponse(t, handler, http.MethodPost, strings.Replace(cancel, "/lab/", "/foreign/", 1), freshnessToken, "", "{}", http.StatusForbidden)
	scheduleResponse(t, handler, http.MethodPost, cancel, freshnessToken, "", `{"force":true}`, http.StatusBadRequest)
	submit("budget-before-cancel", http.StatusTooManyRequests)

	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_cancellation
		CHECK (COALESCE(convert_from(body,'UTF8')::jsonb->>'reason','')<>'canceled_before_dispatch') NOT VALID`)
	scheduleResponse(t, handler, http.MethodPost, cancel, freshnessToken, "", "{}", http.StatusServiceUnavailable)
	if got := opFor(firstPath, freshnessToken); got.Status != "awaiting_approval" || !got.CanCancelBeforeDispatch {
		t.Fatalf("rollback lost pending operation: %+v", got)
	}
	execFreshness(t, db, "ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_cancellation")
	for range 2 {
		res := scheduleResponse(t, handler, http.MethodPost, cancel, tokens["cancel-admin"], "", "{}", http.StatusOK)
		var op operations.Operation
		testsupport.DecodeProjectData(t, res, &op)
		if op.ID != first.ID || op.Status != "failed" || op.OutcomeReason != "canceled_before_dispatch" || op.CanCancelBeforeDispatch {
			t.Fatalf("unexpected cancellation receipt: %+v", op)
		}
	}

	second := submit("budget-after-cancel", http.StatusAccepted)
	if second.ID == first.ID {
		t.Fatal("a new submission reused the original operation")
	}
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var stdout bytes.Buffer
	if err := commands.RunOperationsClient(t.Context(), []string{"cancel", "lab", "compute", second.ID},
		server.URL, freshnessToken, nil, &stdout, server.Client().Transport); err != nil ||
		!strings.Contains(stdout.String(), `"outcome_reason":"canceled_before_dispatch"`) {
		t.Fatalf("CLI cancellation: %v %s", err, stdout.String())
	}
	var total, audit, requests int
	err = db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_operation_event_outbox WHERE convert_from(body,'UTF8')::jsonb->>'reason'='canceled_before_dispatch'),
		(SELECT count(*) FROM cmp_project_audit WHERE outcome='canceled_before_dispatch'
			AND ((subject_id,actor_id)=($1,'cancel-admin') OR (subject_id,actor_id)=($2,'viewer'))),
		(SELECT count(*) FROM cmp_operation_tasks WHERE id IN ($1,$2))`, first.ID, second.ID).Scan(&total, &audit, &requests)
	if err != nil || total != 2 || audit != 2 || requests != 0 {
		t.Fatalf("cancellation events=%d actor audit=%d tasks=%d: %v", total, audit, requests, err)
	}
	for _, key := range []string{"race-one", "race-two", "race-three"} {
		pending := submit(key, http.StatusAccepted)
		runCancellationApprovalRace(t, handler, base+"/operations/"+pending.ID, tokens["cancel-reviewer"])
		var active bool
		err := db.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT FROM cmp_operation_tasks
			WHERE id=$1 AND status IN ('queued','leased'))`, pending.ID).Scan(&active)
		if err != nil || active {
			t.Fatalf("concurrent approval left dispatchable work: %t %v", active, err)
		}
	}
	spec := freshnessRequest(t, handler, "/openapi.json", "")
	var doc openapi.Document
	if err := json.Unmarshal(spec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	op := doc.Paths["/v1/tenants/{tenant}/projects/{project}/operations/{operation}/cancellation"].Post
	if op == nil || op.RequestBody == nil || len(op.Security) != 2 || op.Responses["409"].Description == "" {
		t.Fatalf("cancellation OpenAPI: %+v", op)
	}
}

func runCancellationApprovalRace(t *testing.T, handler http.Handler, path, reviewer string) {
	t.Helper()
	start := make(chan struct{})
	status := func(suffix, token, body string) <-chan int {
		result := make(chan int, 1)
		go func() {
			<-start
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path+suffix, strings.NewReader(body))
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			result <- response.Code
		}()
		return result
	}
	approve := status("/approval", reviewer, `{"decision":"approve"}`)
	cancel := status("/cancellation", freshnessToken, "{}")
	close(start)
	if code := <-cancel; code != http.StatusOK {
		t.Fatalf("pending or approved withdrawal returned %d", code)
	}
	if code := <-approve; code != http.StatusOK && code != http.StatusConflict {
		t.Fatalf("concurrent approval returned %d", code)
	}
}
