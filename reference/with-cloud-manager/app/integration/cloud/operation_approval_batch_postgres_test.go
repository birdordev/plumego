package cloudtest

import (
	"database/sql"
	"testing"

	alertservice "with-cloud-manager/app/services/alerts"
	"with-cloud-manager/internal/alerts"
)

func TestAcceptanceOperationApprovalDeadlineBatches(t *testing.T) {
	db, _ := prepareFreshnessReport(t)
	seedApprovalDeadlines(t, db)
	execFreshness(t, db, `INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('foreign','tc','ap-test','instance',1,now());
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('foreign','viewer','service','fixture','foreign-viewer');
		INSERT INTO cmp_instance_operation_budgets (tenant_id,project_id,approval_timeout_seconds)
		VALUES ('lab','compute',60),('foreign','compute',60);
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,'approval-batch-'||n,'fixture','Stopped',generation FROM cmp_inventory_scopes
			CROSS JOIN LATERAL generate_series(1,CASE WHEN tenant_id='lab' THEN 52 ELSE 1 END) AS v(n)
			WHERE (tenant_id,account_id,region,kind) IN (('lab','ali','cn-test','instance'),('foreign','tc','ap-test','instance'));
		INSERT INTO cmp_instance_operations
			(operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,region,action,status,
			 idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,created_at)
		SELECT s.tenant_id||'-'||o.external_id,s.tenant_id,'compute','viewer',s.scope_id,o.external_id,s.account_id,s.region,
			'start','awaiting_approval',o.external_id,decode(repeat('00',32),'hex'),1,1,1,now()-interval '1 hour'
		FROM cmp_inventory_scopes s JOIN cmp_inventory_objects o USING (scope_id)
		WHERE o.external_id LIKE 'approval-batch-%'`)
	const locked = "lab-approval-batch-1"
	holding, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holding.Rollback() }()
	var id string
	if err := holding.QueryRowContext(t.Context(), "SELECT operation_id FROM cmp_instance_operations WHERE operation_id=$1 FOR UPDATE", locked).
		Scan(&id); err != nil {
		t.Fatal(err)
	}

	worker := alerts.NewStore(db).WithProjectEvaluation(alertservice.EvaluateProjectAlerts)
	evaluate := func() {
		t.Helper()
		duePowerAlerts(t, db, "compute")
		if worked, err := worker.EvaluateNext(t.Context()); err != nil || !worked {
			t.Fatalf("expiry batch: worked=%t err=%v", worked, err)
		}
	}
	evaluate()
	assertPendingApprovals(t, db, 2)
	var pending bool
	err = holding.QueryRowContext(t.Context(), "SELECT pending FROM cmp_operation_approval_deadlines WHERE operation_id=$1", locked).Scan(&pending)
	if err != nil || !pending {
		t.Fatalf("expiry did not skip the locked operation: %t %v", pending, err)
	}
	if err := holding.Commit(); err != nil {
		t.Fatal(err)
	}
	evaluate()
	assertPendingApprovals(t, db, 0)
}

func assertPendingApprovals(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var active, foreign, delayed int
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM cmp_operation_approval_deadlines WHERE tenant_id='lab' AND pending),
		(SELECT count(*) FROM cmp_operation_approval_deadlines WHERE tenant_id='foreign' AND pending),
		(SELECT count(*) FROM cmp_project_alerts WHERE tenant_id='lab' AND rule='operation_delayed')`).
		Scan(&active, &foreign, &delayed)
	if err != nil || active != want || foreign != 1 || delayed != 0 {
		t.Fatalf("expiry workload pending=%d expected=%d foreign=%d delayed=%d: %v", active, want, foreign, delayed, err)
	}
}
