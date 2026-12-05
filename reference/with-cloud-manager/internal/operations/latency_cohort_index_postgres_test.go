package operations

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceLatencyCohortIndexUnderHistoryGrowth(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, inventory.Migrate, Migrate} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		VALUES ('tenant','operator','service','fixture','operator');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('tenant','cold','project','tencent-cvm','fixture/cold','100000000001','write_enabled'),
		       ('tenant','hot','project','alibaba-ecs','fixture/hot','1000000000000002','write_enabled');
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT 'tenant',account_id,'ap-test','instance',1,now() FROM cmp_cloud_accounts;
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'vm','vm','stopped',1 FROM cmp_inventory_scopes;
		INSERT INTO cmp_instance_operations
			(operation_id,tenant_id,project_id,principal_id,account_id,region,scope_id,external_id,action,status,
			 idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,created_at)
		SELECT 'op-'||n,'tenant','project','operator',account_id,'ap-test',scope_id,'vm','start','failed',
			'op-'||n,decode(repeat('00',32),'hex'),1,1,1,'2026-11-11T00:00:00Z'::timestamptz+n*interval '1 second'
		FROM generate_series(1,200012) n
		JOIN cmp_inventory_scopes s ON s.account_id=CASE WHEN n>200000 THEN 'cold' ELSE 'hot' END;
		ANALYZE cmp_instance_operations`)
	exec(`INSERT INTO cmp_operation_tasks (id,topic,tenant_id,priority,status,attempts,max_attempts,available_at,created_at,updated_at)
		VALUES ('op-200001',$1,'tenant',0,'done',1,8,now(),now(),now()),
		       ('op-200002','unrelated-topic','tenant',0,'done',1,8,now(),now(),now())`, cronJobSuspensionTopic)

	exec("CREATE INDEX cmp_project_operation_latency_cohort ON cmp_instance_operations (account_id,created_at)")
	if err := MigrateLatencyCohortIndex(ctx, db); !errors.Is(err, ErrLatencyCohortIndexConflict) {
		t.Fatalf("conflicting index was accepted: %v", err)
	}
	var applied bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM cmp_migrations WHERE version=$1)", LatencyCohortIndexMigration).
		Scan(&applied); err != nil || applied {
		t.Fatalf("conflicting migration was recorded: applied=%t error=%v", applied, err)
	}
	exec("DROP INDEX cmp_project_operation_latency_cohort")
	for range 2 {
		if err := MigrateLatencyCohortIndex(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec("ANALYZE cmp_instance_operations")

	filter := LatencyFilter{
		BacklogFilter:          BacklogFilter{Account: "cold", Region: "ap-test"},
		Action:                 "start",
		From:                   time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC),
		Until:                  time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC),
		OperationIDsHash:       true,
		OperationTargetsHash:   true,
		OperationResourcesHash: true,
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	}()
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode=force_generic_plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `PREPARE cmp_latency_fixture AS `+
		latencyQuery(filter)); err != nil {
		t.Fatal(err)
	}
	var plan string
	err = tx.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE cmp_latency_fixture
		('tenant','project','2026-11-10T00:00:00Z','2026-11-15T00:00:00Z','cold','ap-test','start',10001,
		 true,true,true,ARRAY['cmp.instance.v1'])`).Scan(&plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "DEALLOCATE cmp_latency_fixture"); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"cmp_project_operation_latency_cohort", "(account_id = $5)", "(region = $6)", "(action = $7)"} {
		if !strings.Contains(plan, expected) {
			t.Fatalf("the generic plan missed the scoped index condition %q: %s", expected, plan)
		}
	}
	filter.WorkerRevision = strings.Repeat("a", 40)
	if _, err := tx.ExecContext(ctx, `PREPARE cmp_revision_fixture (text,text,timestamptz,timestamptz,text,text,text,int,text) AS `+
		latencyWorkerRevisionSQL); err != nil {
		t.Fatal(err)
	}
	err = tx.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE cmp_revision_fixture
		('tenant','project','2026-11-10T00:00:00Z','2026-11-15T00:00:00Z','cold','ap-test','start',10001,'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')`).Scan(&plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "DEALLOCATE cmp_revision_fixture"); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"cmp_project_operation_latency_cohort", "(account_id = $5)", "(region = $6)", "(action = $7)"} {
		if !strings.Contains(plan, expected) {
			t.Fatalf("the revision plan missed the scoped index condition %q: %s", expected, plan)
		}
	}

	var report LatencyReport
	if err := readLatency(ctx, tx, identity.Scope{Tenant: "tenant", Project: "project"}, filter, &report); err != nil {
		t.Fatal(err)
	}
	if report.Summary.Accepted != 12 || report.Summary.Enqueued != 1 || report.Summary.Failed != 12 || report.Summary.Pending != 0 ||
		len(report.Providers) != 1 || report.Providers[0].Provider != "tencent-cvm" || report.Providers[0].Enqueued != 1 || len(report.OperationIDsSHA256) != 64 ||
		len(report.OperationTargetsSHA256) != 64 || len(report.OperationResourcesSHA256) != 64 {
		t.Fatalf("cohort report included unrelated history or lost its digest: %+v", report)
	}
	evidence, err := readWorkerRevisionEvidence(ctx, tx, identity.Scope{Tenant: "tenant", Project: "project"}, filter)
	if err != nil || evidence == nil || *evidence != (WorkerRevisionEvidence{Revision: filter.WorkerRevision, NotDispatched: 12}) {
		t.Fatalf("revision assessment included unrelated history: %+v %v", evidence, err)
	}
}
