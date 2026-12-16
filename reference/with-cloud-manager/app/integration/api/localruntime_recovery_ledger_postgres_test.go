package apitest

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	cloudapp "with-cloud-manager/app"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/app/localruntime"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/internal/dbtest"
)

const recoveryLedgerPath = "/v1/tenants/tenant/projects/project/recovery-operations"

type recoveryLedgerTestPage struct {
	Items []recoveryLedgerTestEntry `json:"items"`
	Next  string                    `json:"next"`
}

type recoveryLedgerTestEntry struct {
	RTODeadlineAt  time.Time `json:"rto_deadline_at"`
	OverdueAsOf    time.Time `json:"overdue_as_of"`
	Reconciliation bool      `json:"reconciliation"`
	ID             string    `json:"id"`
	Connector      string    `json:"connector"`
	Kind           string    `json:"kind"`
	Status         string    `json:"status"`
	Budget         *struct {
		MaxRPOMS int64 `json:"max_rpo_ms,string"`
		MaxRTOMS int64 `json:"max_rto_ms,string"`
	} `json:"budget"`
	Timeline *struct {
		RecoveryPointAt time.Time `json:"recovery_point_at"`
		ReferenceAt     time.Time `json:"reference_at"`
		StartedAt       time.Time `json:"started_at"`
		WindowStart     time.Time `json:"window_start"`
		WindowEnd       time.Time `json:"window_end"`
		FailureAt       time.Time `json:"failure_at"`
		ReplayCutoffAt  time.Time `json:"replay_cutoff_at"`
		LastCommitAt    time.Time `json:"last_commit_at"`
	} `json:"timeline"`
	Measurement *struct {
		RPOMS      int64     `json:"observed_rpo_ms,string"`
		RTOMS      int64     `json:"observed_rto_ms,string"`
		ReadBack   time.Time `json:"read_back_at"`
		Objectives bool      `json:"objectives_met"`
	} `json:"measurement"`
}

func TestAcceptanceRecoveryLedger(t *testing.T) {
	t.Parallel()
	db := dbtest.Open(t)
	actors := seedRecoveryLedgerActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	send("GET", "/readyz", "", "", 200, nil)
	seedRecoveryLedgerOperations(t, db, send)

	rpoMet, pgFailure := settleLedgerPITR(t, send, "postgres", "pg-met", true)
	rpoMissed, mysqlFailure := settleLedgerPITR(t, send, "mysql", "mysql-missed", false)
	for _, check := range []struct {
		id, kind, status string
		proof            delivery.PITREvidence
		failure, cutoff  time.Time
	}{
		{"pg-met", "site-postgres-pitr", "succeeded", rpoMet, pgFailure, rpoMet.LastCommitAt.Add(100 * time.Millisecond)},
		{"mysql-missed", "site-mysql-pitr", "rejected", rpoMissed, mysqlFailure, rpoMissed.LastCommitAt},
	} {
		entry := assertRecoveryLedgerMeasurement(t, func(path string, out any) {
			send("GET", path, "viewer", "", 200, out)
		}, check.kind, check.id, check.status,
			check.proof.ObservedRPOMS, check.proof.ObservedRTOMS, check.proof.ReadBackAt, check.proof.ObjectivesMet)
		if entry.Timeline == nil || !entry.Timeline.LastCommitAt.Equal(check.proof.LastCommitAt) ||
			!entry.Timeline.ReplayCutoffAt.Equal(check.cutoff) || !entry.Timeline.FailureAt.Equal(check.failure) {
			t.Fatalf("unexpected PITR timeline for %s: %+v", check.id, entry.Timeline)
		}
	}

	var first, next recoveryLedgerTestPage
	raw := send("GET", recoveryLedgerPath, "viewer", "", 200, &first)
	if strings.Contains(raw, "fixture-private-data") || strings.Contains(raw, `"plan_sha256"`) ||
		strings.Contains(raw, `"sample_sha256"`) || strings.Contains(raw, `"manifest"`) {
		t.Fatal("recovery ledger exposed plan or private proof fields")
	}
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatalf("unexpected first page: %d entries, cursor present=%t", len(first.Items), first.Next != "")
	}
	send("GET", recoveryLedgerPath+"?after="+url.QueryEscape(first.Next), "viewer", "", 200, &next)
	if len(next.Items) != 8 || next.Next != "" {
		t.Fatalf("unexpected next page: %d entries, cursor present=%t", len(next.Items), next.Next != "")
	}
	seen := map[[2]string]bool{}
	for _, row := range append(first.Items, next.Items...) {
		key := [2]string{row.Connector, row.ID}
		if seen[key] || row.ID == "non-recovery" || row.ID == "out-of-project" {
			t.Fatalf("duplicate or out-of-scope row: %v", key)
		}
		seen[key] = true
	}
	if !seen[[2]string{"site", "history-1"}] || !seen[[2]string{"second", "history-1"}] {
		t.Fatal("connector identity was lost when operation IDs collided")
	}
	var legacy recoveryLedgerTestPage
	send("GET", recoveryLedgerPath+"?connector=second&kind=site-postgres-stream-restore&status=succeeded", "viewer", "", 200, &legacy)
	if len(legacy.Items) != 1 || legacy.Items[0].ID != "legacy" || legacy.Items[0].Measurement != nil || legacy.Items[0].Budget != nil || legacy.Items[0].Timeline != nil {
		t.Fatalf("legacy outcome was not preserved without invented metrics: %+v", legacy)
	}
	send("GET", recoveryLedgerPath, "", "", 401, nil)
	send("GET", strings.Replace(recoveryLedgerPath, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	send("GET", recoveryLedgerPath+"?connector=site&after="+url.QueryEscape(first.Next), "viewer", "", 400, nil)
	var targeted recoveryLedgerTestPage
	send("GET", recoveryLedgerPath+"?target=history", "viewer", "", 200, &targeted)
	if len(targeted.Items) != 50 || targeted.Next == "" {
		t.Fatal("目标筛选缺少下一页")
	}
	var tail recoveryLedgerTestPage
	follow := "&after=" + url.QueryEscape(targeted.Next)
	send("GET", recoveryLedgerPath+"?target=history"+follow, "viewer", "", 200, &tail)
	if len(tail.Items) != 4 || tail.Next != "" {
		t.Fatal("目标筛选分页混入其他记录")
	}
	send("GET", recoveryLedgerPath+"?target=billing"+follow, "viewer", "", 400, nil)
	var missed recoveryLedgerTestPage
	send("GET", recoveryLedgerPath+"?connector=site&kind=site-mysql-pitr&target=billing&outcome=missed_rpo", "viewer", "", 200, &missed)
	if len(missed.Items) != 1 || missed.Items[0].ID != "mysql-missed" {
		t.Fatalf("RPO 超限筛选错误 %+v", missed)
	}
	for _, query := range []string{"target=", "target=site%2Fdb", "target=billing&target=history", "outcome=missed_other", "kind=compose", "status=pending", "after=invalid", "connector=invalid%2Fsite", "connector=site&connector=second", "limit=1", "outcome=unknown", "outcome=met&outcome=missed"} {
		send("GET", recoveryLedgerPath+"?"+query, "viewer", "", 400, nil)
	}
	assertRecoveryLedgerCache(t, send)
	assertRecoveryLedgerOutcomeFilters(t, db, send)
	assertRecoveryLedgerDateFilters(t, db, send)
	assertOverdueRecoveryReceipt(t, send)
}

func TestRecoveryLedgerInvalidProofPages(t *testing.T) {
	db := dbtest.Open(t)
	actors := seedRecoveryLedgerActors(t, db)
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := api.Prepare(); err != nil {
		t.Fatal(err)
	}
	send := diagnosticSender(t, api, actors)
	seedRecoveryLedgerOperations(t, db, send)
	settleLedgerPITR(t, send, "mysql", "original", true)
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status,created_at,dispatch_at,receipt)
 SELECT tenant_id,project_id,connector_id,'copy-'||i,plan,requester,status,created_at+i*interval '1 second',dispatch_at,receipt
 FROM cmp_local_operations CROSS JOIN generate_series(1,55) i WHERE operation_id='original'`)
	const path = recoveryLedgerPath + "?kind=site-mysql-pitr&outcome="
	var met, first, next recoveryLedgerTestPage
	send("GET", path+"met", "viewer", "", 200, &met)
	if len(met.Items) != 1 || met.Items[0].ID != "original" || met.Next != "" {
		t.Fatalf("valid result hidden: %+v", met)
	}
	send("GET", path+"unmeasured", "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatal("missing first evidence page")
	}
	send("GET", path+"unmeasured&after="+url.QueryEscape(first.Next), "viewer", "", 200, &next)
	if len(next.Items) != 5 || next.Next != "" {
		t.Fatal("missing evidence continuation")
	}
	for i, row := range append(first.Items, next.Items...) {
		if row.ID != "copy-"+strconv.Itoa(55-i) || row.Measurement != nil || row.Budget == nil {
			t.Fatalf("invalid measurement at %d", i)
		}
	}
}

func assertRecoveryLedgerDateFilters(t *testing.T, db *sql.DB, send diagnosticSend) {
	t.Helper()
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations
		(tenant_id,project_id,connector_id,operation_id,plan,requester,status,created_at)
		SELECT 'tenant','project','second',id,'{"kind":"site-postgres-restore","target":"billing","sha256":"fixture"}',
			'admin','succeeded',created_at
		FROM (
			SELECT 'dated-'||i AS id, '2040-02-29 00:00:00+00'::timestamptz + i * interval '1 second' AS created_at
			FROM generate_series(0,50) AS fixture(i)
			UNION ALL VALUES
				('before-midnight','2040-02-28 23:59:59.999999+00'::timestamptz),
				('last-microsecond','2040-02-29 23:59:59.999999+00'::timestamptz),
				('next-midnight','2040-03-01 00:00:00+00'::timestamptz)
		) AS dates`)

	const filtered = recoveryLedgerPath + "?connector=second&kind=site-postgres-restore&status=succeeded"
	const from = "&from=2040-02-29"
	const through = "&through=2040-02-29"
	var first, second recoveryLedgerTestPage
	send("GET", filtered+from+through, "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" || first.Items[0].ID != "last-microsecond" {
		t.Fatalf("unexpected first date-window page: %d records, cursor present=%t", len(first.Items), first.Next != "")
	}
	after := "&after=" + url.QueryEscape(first.Next)
	send("GET", filtered+from+through+after, "viewer", "", 200, &second)
	if len(second.Items) != 2 || second.Next != "" || second.Items[0].ID != "dated-1" || second.Items[1].ID != "dated-0" {
		t.Fatalf("unexpected date-window continuation: %+v", second)
	}
	send("GET", filtered+from+after, "viewer", "", 400, nil)
	send("GET", filtered+through+after, "viewer", "", 400, nil)

	var openEnd, openStart recoveryLedgerTestPage
	send("GET", filtered+"&from=2040-03-01", "viewer", "", 200, &openEnd)
	if len(openEnd.Items) != 1 || openEnd.Items[0].ID != "next-midnight" {
		t.Fatalf("unexpected open-ended date window: %+v", openEnd)
	}
	send("GET", filtered+"&through=2040-02-28", "viewer", "", 200, &openStart)
	if len(openStart.Items) != 1 || openStart.Items[0].ID != "before-midnight" {
		t.Fatalf("unexpected open-start date window: %+v", openStart)
	}
	for _, query := range []string{"from=2040-02-30", "through=2040-2-09", "from=0000-01-01", "through=2040-02-29T00:00:00Z",
		"from=2040-03-01&through=2040-02-29", "from=2040-02-29&from=2040-02-28", "through="} {
		send("GET", recoveryLedgerPath+"?"+query, "viewer", "", 400, nil)
	}
}

func assertRecoveryLedgerOutcomeFilters(t *testing.T, db *sql.DB, send diagnosticSend) {
	t.Helper()
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations
		(tenant_id,project_id,connector_id,operation_id,plan,requester,status,created_at)
		SELECT 'tenant','project','site','pending-'||i,'{"kind":"site-postgres-pitr","target":"billing",
			"sha256":"fixture","manifest":"{\"max_rpo_ms\":0,\"max_rto_ms\":10000}"}','admin',
			CASE WHEN i=1 THEN 'uncertain' ELSE 'requested' END,statement_timestamp()
		FROM generate_series(1,55) AS fixture(i);
		INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status)
		VALUES ('tenant','project','site','terminal-unmeasured','{"kind":"site-postgres-pitr","target":"billing",
			"sha256":"fixture","manifest":"{\"max_rpo_ms\":0,\"max_rto_ms\":10000}"}','admin','rejected')`)
	for _, test := range []struct{ query, id string }{
		{"outcome=met&kind=site-postgres-pitr", "pg-met"},
		{"outcome=missed&status=rejected", "mysql-missed"},
		{"outcome=unmeasured&status=rejected", "terminal-unmeasured"},
		{"outcome=unbudgeted&connector=second&status=succeeded", "legacy"},
	} {
		var page recoveryLedgerTestPage
		send("GET", recoveryLedgerPath+"?"+test.query, "viewer", "", 200, &page)
		if len(page.Items) != 1 || page.Items[0].ID != test.id {
			t.Fatalf("unexpected result for %s: %+v", test.query, page)
		}
	}
	var first, second recoveryLedgerTestPage
	const pending = recoveryLedgerPath + "?outcome=pending&connector=site"
	send("GET", pending, "viewer", "", 200, &first)
	if len(first.Items) != 50 || first.Next == "" {
		t.Fatalf("unexpected pending first page length or cursor: %d/%t", len(first.Items), first.Next != "")
	}
	follow := "&after=" + url.QueryEscape(first.Next)
	send("GET", pending+follow, "viewer", "", 200, &second)
	if len(second.Items) != 5 || second.Next != "" {
		t.Fatalf("unexpected pending second page length or cursor: %d/%t", len(second.Items), second.Next != "")
	}
	seen := make(map[string]bool, 55)
	for _, item := range append(first.Items, second.Items...) {
		if seen[item.ID] || item.Budget == nil || item.Measurement != nil || !strings.HasPrefix(item.ID, "pending-") {
			t.Fatalf("duplicate or unexpected pending result: %+v", item)
		}
		seen[item.ID] = true
	}
	send("GET", strings.Replace(pending, "outcome=pending", "outcome=missed", 1)+follow, "viewer", "", 400, nil)
	const overdue = recoveryLedgerPath + "?connector=site&target=billing&outcome=overdue"
	send("GET", overdue+follow, "viewer", "", 400, nil)
	send("GET", strings.Replace(overdue, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	var overdueFirst, overdueLast recoveryLedgerTestPage
	send("GET", overdue, "viewer", "", 200, &overdueFirst)
	if len(overdueFirst.Items) != 0 {
		t.Fatal("缺少故障时间时不应推算截止时间")
	}
	diagnosticExec(t, db, `UPDATE cmp_local_operations SET plan=jsonb_set(plan,'{manifest}',
    to_jsonb(((plan->>'manifest')::jsonb || '{"failure_at":"2025-01-02T03:04:05.000123Z"}'::jsonb)::text))
    WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id LIKE 'pending-%'`)
	send("GET", overdue, "viewer", "", 200, &overdueFirst)
	if len(overdueFirst.Items) != 50 || overdueFirst.Next == "" {
		t.Fatal("逾期首页缺少记录或游标")
	}
	send("GET", overdue+"&after="+overdueFirst.Next, "viewer", "", 200, &overdueLast)
	if len(overdueLast.Items) != 5 || overdueLast.Next != "" {
		t.Fatal("逾期末页记录数错误")
	}
	for _, row := range append(overdueFirst.Items, overdueLast.Items...) {
		if !row.OverdueAsOf.After(row.RTODeadlineAt) || !row.OverdueAsOf.Equal(overdueFirst.Items[0].OverdueAsOf) ||
			row.RTODeadlineAt.Format(time.RFC3339Nano) != "2025-01-02T03:04:15.000123Z" || row.Measurement != nil {
			t.Fatalf("逾期判定异常 %+v", row)
		}
	}
	const reconcile = recoveryLedgerPath + "?connector=site&outcome=reconciliation"
	send("GET", reconcile+follow, "viewer", "", 400, nil)
	check := func(expected bool) {
		t.Helper()
		var page recoveryLedgerTestPage
		send("GET", reconcile, "viewer", "", 200, &page)
		if !expected && len(page.Items) == 0 {
			return
		}
		if !expected || len(page.Items) != 1 || page.Items[0].ID != "pending-1" || !page.Items[0].Reconciliation || page.Items[0].Measurement != nil {
			t.Fatalf("unexpected reconciliation list: %+v", page.Items)
		}
	}
	check(false)
	const update = `UPDATE cmp_local_operations SET `
	const where = ` WHERE tenant_id='tenant' AND project_id='project' AND connector_id='site' AND operation_id='pending-1'`
	diagnosticExec(t, db, update+`dispatch_at=statement_timestamp(),status='claimed',claim_until=statement_timestamp()+interval '1 hour'`+where)
	check(false)
	diagnosticExec(t, db, update+`claim_until=statement_timestamp()-interval '1 second'`+where)
	check(true)
	diagnosticExec(t, db, update+`status='uncertain'`+where)
	check(true)
	diagnosticExec(t, db, update+`plan=jsonb_set(plan,'{kind}','"site-recovery-drill"'),receipt='{"state":"recovery_files_pending"}' `+where)
	check(false)
	// 再次批准文件发布后仍保留旧回执，领取超时须重新核对。
	diagnosticExec(t, db, update+`status='claimed'`+where)
	check(true)
	send("GET", strings.Replace(reconcile, "/projects/project/", "/projects/restricted/", 1), "viewer", "", 403, nil)
	diagnosticExec(t, db, update+`status='rejected',receipt=NULL`+where)
	check(false)
	var terminal recoveryLedgerTestPage
	send("GET", overdue+"&status=rejected", "viewer", "", 200, &terminal)
	if len(terminal.Items) != 0 {
		t.Fatal("终态操作仍显示为等待逾期")
	}
}

func seedRecoveryLedgerActors(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	if err := cloudapp.MigrateCloudManagerSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	actors := seedWorkspaceEditActors(t, db)
	diagnosticExec(t, db, `INSERT INTO cmp_projects VALUES ('tenant','restricted');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES
			('tenant','agent-other','service','test','agent-other'),('tenant','agent-private','service','test','agent-private');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES
			('tenant','project','agent-other','viewer'),('tenant','restricted','agent-private','viewer');
		INSERT INTO cmp_project_service_accounts (tenant_id,project_id,principal_id) VALUES
			('tenant','project','agent-other'),('tenant','restricted','agent-private');
		INSERT INTO cmp_local_connectors (tenant_id,project_id,connector_id,agent_id) VALUES
			('tenant','project','second','agent-other'),('tenant','restricted','site','agent-private')`)
	return actors
}

func seedRecoveryLedgerOperations(t *testing.T, db *sql.DB, send diagnosticSend) {
	t.Helper()
	send("POST", strings.TrimSuffix(editConnector, "/site"), "admin", `{"id":"site","agent":"agent"}`, 201, nil)
	hash := strings.Repeat("a", 64)
	plan := localruntime.OperationPlan{Kind: "site-postgres-restore", Target: "billing", Action: "restore", Version: "v1",
		SHA256: hash, ArtifactSHA256: hash, BaselineSHA256: hash}
	send("POST", editConnector+"/operations", "admin", workspaceJSON(t, localruntime.OperationInput{ID: "awaiting-review", Plan: plan}), 201, nil)
	diagnosticExec(t, db, `INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status,created_at)
		SELECT 'tenant','project',connector,'history-'||i,
			jsonb_build_object('kind','site-mysql-restore','target','history','sha256',repeat('1',64)),
			'admin','cancelled',statement_timestamp()-interval '1 day'
		FROM (VALUES ('site'),('second')) AS connectors(connector) CROSS JOIN generate_series(1,27) AS fixtures(i);
		INSERT INTO cmp_local_operations (tenant_id,project_id,connector_id,operation_id,plan,requester,status,receipt) VALUES
		('tenant','project','second','legacy',
		 '{"kind":"site-postgres-stream-restore","target":"archive","sha256":"legacy","manifest":"fixture-private-data"}',
		 'admin','succeeded','{"state":"restored","detail":"fixture-private-data"}'),
		('tenant','project','site','non-recovery','{"kind":"compose","target":"dev"}','admin','requested',NULL),
		('tenant','restricted','site','out-of-project','{"kind":"site-postgres-restore","target":"elsewhere"}','admin','requested',NULL)`)
}

func settleLedgerPITR(t *testing.T, send diagnosticSend, engine, id string, met bool) (delivery.PITREvidence, time.Time) {
	t.Helper()
	failure := time.Now().UTC().Add(-time.Minute)
	plan, report := pitrFixture(t, engine, id, strings.Repeat("a", 64), failure, met)
	receipt := localruntime.OperationReceipt{SHA256: plan.SHA256, Status: "succeeded", State: "restored"}
	if engine == "postgres" {
		var approved delivery.PostgresPITRApproval
		if err := json.Unmarshal([]byte(plan.Manifest), &approved); err != nil {
			t.Fatal(err)
		}
		approved.RecoverUntil = report.LastCommitAt.Add(100 * time.Millisecond)
		body, err := json.Marshal(approved)
		if err != nil {
			t.Fatal(err)
		}
		fingerprint := sha256.Sum256(body)
		plan.Manifest, plan.SHA256 = string(body), hex.EncodeToString(fingerprint[:])
		report.PlanSHA256, receipt.SHA256 = plan.SHA256, plan.SHA256
		receipt.PostgresPITR = &report
	} else {
		receipt.MySQLPITR = &report
	}
	if !met {
		receipt.Status, receipt.State = "rejected", "recovery_objectives_missed"
	}
	settleLedgerRestore(t, send, plan, id, receipt)
	return report, failure
}

func assertRecoveryLedgerCache(t *testing.T, send diagnosticSend) {
	t.Helper()
	hash := strings.Repeat("a", 64)
	failure := time.Now().UTC().Add(-time.Minute)
	approval := delivery.CacheAOFApproval{Name: "cache-ledger", RecoveryPoint: "aof-point", Engine: "valkey",
		BindingSHA256: hash, ManifestSHA256: hash, WindowStart: failure.Add(-time.Second),
		WindowEnd: failure, FailureAt: failure, MaxRPOMS: math.MaxInt64, MaxRTOMS: 180000,
		Shards: []delivery.CacheAOFShardSummary{{Name: "primary", Artifact: hash[:12]}}}
	body, err := json.Marshal(approval)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(body)
	plan := localruntime.OperationPlan{Kind: "site-cache-aof-restore", Target: approval.Name, Action: "restore",
		SHA256: hex.EncodeToString(fingerprint[:]), Manifest: string(body), ArtifactSHA256: hash}
	const id = "cache-measured"
	proof, ok := approval.Evidence(id, plan.SHA256, hash, time.Now().UTC())
	if !approval.Valid() || !ok || !proof.ObjectivesMet {
		t.Fatal("expected a valid cache AOF proof")
	}
	settleLedgerRestore(t, send, plan, id, localruntime.OperationReceipt{
		SHA256: plan.SHA256, Status: "succeeded", State: "restored", CacheAOFRestore: &proof,
	})
	entry := assertRecoveryLedgerMeasurement(t, func(path string, out any) {
		send("GET", path, "viewer", "", 200, out)
	}, plan.Kind, id, "succeeded", proof.ObservedRPOMS, proof.ObservedRTOMS, proof.ReadBackAt, proof.ObjectivesMet)
	if entry.Timeline == nil || !entry.Timeline.WindowStart.Equal(approval.WindowStart) ||
		!entry.Timeline.WindowEnd.Equal(approval.WindowEnd) || !entry.Timeline.FailureAt.Equal(approval.FailureAt) {
		t.Fatalf("unexpected AOF recovery window: %+v", entry.Timeline)
	}
	var read recoveryLedgerTestPage
	raw := send("GET", recoveryLedgerPath+"?kind="+plan.Kind, "viewer", "", 200, &read)
	if len(read.Items) != 1 || read.Items[0].Budget == nil || read.Items[0].Budget.MaxRPOMS != math.MaxInt64 ||
		!strings.Contains(raw, `"max_rpo_ms":"9223372036854775807"`) {
		t.Fatal("recovery budget lost integer precision")
	}
}

func authorizeLedgerRestore(t *testing.T, send diagnosticSend, plan localruntime.OperationPlan, id string) string {
	t.Helper()
	operations := editConnector + "/operations"
	send("POST", operations, "admin", workspaceJSON(t, localruntime.OperationInput{ID: id, Plan: plan}), 201, nil)
	path := operations + "/" + id
	send("PUT", path+"/review", "reviewer", workspaceJSON(t, localruntime.OperationReview{SHA256: plan.SHA256, Action: "approve"}), 200, nil)
	var work localruntime.OperationWork
	send("POST", editConnector+"/operation-claim?mode=target", "agent", "", 200, &work)
	if work.Mode != "execute" || work.Operation == nil || work.Operation.ID != id || work.Lease == "" {
		t.Fatalf("recovery %s was not claimed", id)
	}
	send("POST", path+"/authorize", "agent", workspaceJSON(t, map[string]string{"sha256": plan.SHA256, "lease": work.Lease}), 200, nil)
	return work.Lease
}

func settleLedgerRestore(t *testing.T, send diagnosticSend, plan localruntime.OperationPlan, id string, receipt localruntime.OperationReceipt) {
	t.Helper()
	lease := authorizeLedgerRestore(t, send, plan, id)
	writeLedgerReceipt(t, send, id, lease, receipt)
}

func writeLedgerReceipt(t *testing.T, send diagnosticSend, id, lease string, receipt localruntime.OperationReceipt) {
	t.Helper()
	path := editConnector + "/operations/" + id
	body := struct {
		localruntime.OperationReceipt
		Lease string `json:"lease"`
	}{OperationReceipt: receipt, Lease: lease}
	send("PUT", path+"/receipt", "agent", workspaceJSON(t, body), 200, nil)
}

func assertRecoveryLedgerMeasurement(t *testing.T, get func(string, any), kind, id, status string,
	rpo, rto int64, readBack time.Time, met bool,
) recoveryLedgerTestEntry {
	t.Helper()
	var page recoveryLedgerTestPage
	get(recoveryLedgerPath+"?"+url.Values{"kind": {kind}, "status": {status}}.Encode(), &page)
	for _, entry := range page.Items {
		if entry.ID != id {
			continue
		}
		if entry.Connector != "site" || entry.Kind != kind || entry.Status != status || entry.Budget == nil ||
			entry.Measurement == nil || entry.Measurement.RPOMS != rpo || entry.Measurement.RTOMS != rto ||
			!entry.Measurement.ReadBack.Equal(readBack) || entry.Measurement.Objectives != met {
			t.Fatalf("unexpected recovery ledger entry for %s (want RPO %d, RTO %d): %+v", id, rpo, rto, entry)
		}
		return entry
	}
	t.Fatalf("recovery ledger is missing %s", id)
	return recoveryLedgerTestEntry{}
}

func assertOverdueRecoveryReceipt(t *testing.T, send diagnosticSend) {
	t.Helper()
	const id = "late-cache"
	hash := strings.Repeat("b", 64)
	failure := time.Now().UTC().Add(-time.Minute)
	approval := delivery.CacheAOFApproval{Name: "late-cache", RecoveryPoint: "late-backup", Engine: "valkey",
		BindingSHA256: hash, ManifestSHA256: hash, WindowStart: failure.Add(-time.Second), WindowEnd: failure,
		FailureAt: failure, MaxRPOMS: 5000, MaxRTOMS: 10000,
		Shards: []delivery.CacheAOFShardSummary{{Name: "primary", Artifact: hash[:12]}}}
	body, err := json.Marshal(approval)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	plan := localruntime.OperationPlan{Kind: "site-cache-aof-restore", Action: "restore", Target: approval.Name,
		Manifest: string(body), SHA256: hex.EncodeToString(digest[:]), ArtifactSHA256: hash}
	lease := authorizeLedgerRestore(t, send, plan, id)
	const url = recoveryLedgerPath + "?connector=site&target=late-cache&outcome="
	var pending, settled, missed recoveryLedgerTestPage
	send("GET", url+"overdue", "viewer", "", 200, &pending)
	if len(pending.Items) != 1 || pending.Items[0].ID != id || pending.Items[0].Measurement != nil {
		t.Fatal("写入授权后应提示等待逾期")
	}
	proof, ok := approval.Evidence(id, plan.SHA256, hash, time.Now().UTC())
	if !ok || proof.ObjectivesMet {
		t.Fatal("预期 RTO 超限证据")
	}
	writeLedgerReceipt(t, send, id, lease, localruntime.OperationReceipt{
		SHA256: plan.SHA256, Status: "rejected", State: "recovery_objectives_missed", CacheAOFRestore: &proof,
	})
	send("GET", url+"overdue", "viewer", "", 200, &settled)
	send("GET", url+"missed_rto", "viewer", "", 200, &missed)
	if len(settled.Items) != 0 || len(missed.Items) != 1 || missed.Items[0].Measurement == nil ||
		!missed.Items[0].OverdueAsOf.IsZero() || !missed.Items[0].RTODeadlineAt.Equal(pending.Items[0].RTODeadlineAt) {
		t.Fatal("迟到回执未从等待逾期转为实测超限")
	}
}
