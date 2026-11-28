package cloudtest

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/app/integration/testsupport"
	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
	"with-cloud-manager/internal/operations"
)

const approvalBase = "/v1/tenants/lab/projects/compute"
const approvalBudget = approvalBase + "/operation-budget"
const approvalAdmin = "fixture-approval-deadline-admin-token"
const approvalReviewer = "fixture-approval-deadline-reviewer-token"

func TestAcceptanceOperationApprovalDeadlines(t *testing.T) {
	db, handler := prepareFreshnessReport(t)
	seedApprovalDeadlines(t, db)
	submit := func(asset string) operations.Operation {
		t.Helper()
		return submitApprovalOperation(t, handler, asset, "deadline-"+asset)
	}
	legacy := submit("legacy")
	if readApprovalOperation(t, handler, legacy.ID).ApprovalExpiresAt != nil {
		t.Fatal("existing defaults introduced a deadline")
	}

	scheduleResponse(t, handler, http.MethodPut, approvalBudget, freshnessToken, `"1"`,
		`{"max_active":5,"max_managed_instances":100,"approval_timeout_seconds":60}`, http.StatusForbidden)
	scheduleResponse(t, handler, http.MethodPut, approvalBudget, approvalAdmin, `"1"`,
		`{"max_active":5,"max_managed_instances":100,"approval_timeout_seconds":30}`, http.StatusBadRequest)
	setApprovalTimeout(t, handler)
	expired, approved := submit("expired"), submit("approved")
	confirmed := readApprovalOperation(t, handler, expired.ID)
	if confirmed.ApprovalExpiresAt == nil || confirmed.ApprovalExpiresAt.Sub(confirmed.CreatedAt) != time.Minute {
		t.Fatalf("incorrect immutable deadline: %+v", confirmed)
	}
	update := scheduleResponse(t, handler, http.MethodPut, approvalBudget, approvalAdmin, `"2"`,
		`{"max_active":6,"max_managed_instances":100}`, http.StatusOK)
	if update.Header().Get("ETag") != `"3"` || !strings.Contains(update.Body.String(), `"approval_timeout_seconds":60`) {
		t.Fatalf("legacy bandwidth update changed timeout: %s", update.Body)
	}
	scheduleResponse(t, handler, http.MethodPut, approvalBudget, approvalAdmin, `"2"`,
		`{"max_active":6,"max_managed_instances":100,"approval_timeout_seconds":120}`, http.StatusPreconditionFailed)
	scheduleResponse(t, handler, http.MethodPut, approvalBudget, approvalAdmin, `"3"`,
		`{"max_active":6,"max_managed_instances":100,"approval_timeout_seconds":120}`, http.StatusOK)
	later := submit("later")
	other := readApprovalOperation(t, handler, later.ID)
	if other.ApprovalExpiresAt == nil || other.ApprovalExpiresAt.Sub(other.CreatedAt) != 2*time.Minute {
		t.Fatalf("new request did not capture current setting: %+v", other)
	}
	still := readApprovalOperation(t, handler, expired.ID).ApprovalExpiresAt
	if still == nil || !still.Equal(*confirmed.ApprovalExpiresAt) {
		t.Fatal("changing policy extended a pending approval")
	}

	scheduleResponse(t, handler, http.MethodPost, approvalBase+"/operations/"+approved.ID+"/approval",
		approvalReviewer, "", `{"decision":"approve"}`, http.StatusOK)
	execFreshness(t, db, `UPDATE cmp_operation_approval_deadlines SET expires_at=now()-interval '1 hour' WHERE operation_id IN ($1,$2)`,
		expired.ID, approved.ID)
	assertExpiredApproval(t, db, handler, expired.ID, approved.ID)
	if replacement := submitApprovalOperation(t, handler, "expired", "deadline-replacement"); replacement.ID == expired.ID {
		t.Fatal("expired operation kept the instance active reservation")
	}
	scheduleResponse(t, handler, http.MethodPut, approvalBudget, approvalAdmin, `"4"`,
		`{"max_active":6,"max_managed_instances":100,"approval_timeout_seconds":0}`, http.StatusOK)
	unlimited := submit("unlimited")
	if readApprovalOperation(t, handler, unlimited.ID).ApprovalExpiresAt != nil ||
		readApprovalOperation(t, handler, later.ID).ApprovalExpiresAt == nil {
		t.Fatal("disabling deadlines changed the wrong operation")
	}
}

func submitApprovalOperation(t *testing.T, handler http.Handler, asset, key string) operations.Operation {
	t.Helper()
	body, err := json.Marshal(operations.Input{Account: "ali", Region: "cn-test", AssetID: asset, Action: "start"})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, approvalBase+"/instance-operations", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+freshnessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Idempotency-Key", key)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	requireFreshnessStatus(t, res, http.StatusAccepted)
	var op operations.Operation
	testsupport.DecodeProjectData(t, res, &op)
	if op.Status != "awaiting_approval" {
		t.Fatalf("submission did not require approval: %+v", op)
	}
	return op
}

func seedApprovalDeadlines(t *testing.T, db *sql.DB) {
	t.Helper()
	seedPowerDrift(t, db)
	execFreshness(t, db, `UPDATE cmp_memberships SET role='operator' WHERE (tenant_id,project_id,principal_id)=('lab','compute','viewer');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
			('lab','deadline-admin','service','fixture','deadline-admin'),('lab','deadline-reviewer','service','fixture','deadline-reviewer');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
			('lab','compute','deadline-admin','admin'),('lab','compute','deadline-reviewer','approver');
		INSERT INTO cmp_instance_approval_rules VALUES ('lab','compute','start');
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,v.id,v.id,'Stopped',generation FROM cmp_inventory_scopes CROSS JOIN
				(VALUES ('legacy'),('expired'),('approved'),('later'),('unlimited')) AS v(id)
			WHERE (tenant_id,account_id,region,kind)=('lab','ali','cn-test','instance');
		INSERT INTO cmp_operation_event_sinks (sink_id,tenant_id,project_id,endpoint_hash)
			VALUES ('deadline-owner','lab','compute',decode(repeat('36',32),'hex'))`)
	for principal, token := range map[string]string{"deadline-admin": approvalAdmin, "deadline-reviewer": approvalReviewer} {
		hash := sha256.Sum256([]byte(token))
		execFreshness(t, db, `INSERT INTO cmp_service_tokens (token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,'lab',$2,now()+interval '5 minutes')`, hash[:], principal)
	}
}

func setApprovalTimeout(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"set-budget", "lab", "compute", "--if-match", "1"}
	input := strings.NewReader(`{"max_active":5,"max_managed_instances":100,"approval_timeout_seconds":60}`)
	if err := commands.RunOperationsClient(t.Context(), args, server.URL, approvalAdmin, input, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), `"approval_timeout_seconds":60`) {
		t.Fatalf("project timeout CLI: %v %s", err, output.String())
	}
}

func readApprovalOperation(t *testing.T, handler http.Handler, id string) operations.Operation {
	t.Helper()
	res := freshnessRequest(t, handler, approvalBase+"/operations/"+id, freshnessToken)
	requireFreshnessStatus(t, res, http.StatusOK)
	var op operations.Operation
	testsupport.DecodeProjectData(t, res, &op)
	return op
}

func assertExpiredApproval(t *testing.T, db *sql.DB, handler http.Handler, id, approved string) {
	t.Helper()
	path := approvalBase + "/operations/" + id + "/approval"
	approve := func() {
		t.Helper()
		res := scheduleResponse(t, handler, http.MethodPost, path, approvalReviewer, "", `{"decision":"approve"}`, http.StatusConflict)
		if !strings.Contains(res.Body.String(), `"reason":"approval_expired"`) {
			t.Fatalf("approval deadline response: %s", res.Body)
		}
	}
	approve()
	if _, err := db.ExecContext(t.Context(), "UPDATE cmp_instance_operations SET status='queued' WHERE operation_id=$1", id); err == nil {
		t.Fatal("old approval statement bypassed the database deadline")
	}
	execFreshness(t, db, `ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_fail_approval_expiry
		CHECK (COALESCE(convert_from(body,'UTF8')::jsonb->>'reason','')<>'approval_expired') NOT VALID`)
	worker := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	duePowerAlerts(t, db, "compute")
	if _, err := worker.EvaluateNext(t.Context()); err == nil {
		t.Fatal("outbox fault did not roll back expiry")
	}
	if op := readApprovalOperation(t, handler, id); op.Status != "awaiting_approval" {
		t.Fatalf("failed expiry changed the operation: %+v", op)
	}
	execFreshness(t, db, "ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_fail_approval_expiry")
	runConcurrentProjectEvaluators(t, worker)
	approve()
	if op := readApprovalOperation(t, handler, id); op.Status != "failed" || op.OutcomeReason != "approval_expired" || op.ApprovalExpiresAt == nil {
		t.Fatalf("expiry result: %+v", op)
	}
	if op := readApprovalOperation(t, handler, approved); op.Status != "queued" || op.OutcomeReason != "approval_granted" {
		t.Fatalf("on-time approved operation was affected: %+v", op)
	}
	var audit, delivery, task int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_project_audit WHERE subject_id=$1 AND outcome='approval_expired' AND actor_id IS NULL),
		(SELECT count(*) FROM cmp_operation_event_outbox WHERE convert_from(body,'UTF8')::jsonb->>'reason'='approval_expired'),
		(SELECT count(*) FROM cmp_operation_tasks WHERE id=$1)`, id).Scan(&audit, &delivery, &task)
	if err != nil || audit != 1 || delivery != 1 || task != 0 {
		t.Fatalf("expired approval audit=%d delivery=%d tasks=%d error=%v", audit, delivery, task, err)
	}
}
