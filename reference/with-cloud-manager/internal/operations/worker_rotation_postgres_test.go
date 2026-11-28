package operations

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceOperationWorkerRotation(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := identity.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO cmp_tenants VALUES ('hot')`)
	for _, migrate := range []func(context.Context, *sql.DB) error{inventory.Migrate, Migrate, MigrateWorkerTenantIndexes} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('quiet'),('inactive')`)
	exec(`INSERT INTO cmp_operation_tasks(id,topic,tenant_id,priority,status,attempts,max_attempts,available_at,created_at,updated_at)
		SELECT 'hot-'||n,$1,'hot',100,'queued',0,8,now()-interval '1 hour',now()-interval '1 hour'+n*interval '1 millisecond',now()
		FROM generate_series(1,1000) AS n`, topic)
	exec(`INSERT INTO cmp_operation_tasks(id,topic,tenant_id,priority,status,attempts,max_attempts,available_at,created_at,updated_at) VALUES
		('quiet-first',$1,'quiet',0,'queued',0,8,now(),now()-interval '1 minute',now()),
		('quiet-second',$1,'quiet',0,'queued',0,8,now(),now(),now()),
		('quiet-future',$1,'quiet',0,'queued',0,8,now()+interval '1 hour',now(),now()),
		('inactive-other-topic','other','inactive',100,'queued',0,8,now(),now(),now())`, topic)
	store := NewStore(db).WithTenantRotation()
	stamp, err := store.dbTime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	options := mq.ReserveOptions{Topics: []string{topic}, Limit: 1, Now: stamp, Lease: time.Minute}
	claim := func(ctx context.Context, consumer string) ([]mq.Task, error) {
		opts := options
		opts.ConsumerID = consumer
		return NewStore(db).WithTenantRotation().reserveWorkerTask(ctx, opts)
	}
	for i, want := range []string{"hot-1", "quiet-first", "hot-2"} {
		tasks, err := claim(ctx, fmt.Sprintf("serial-%d", i))
		if err != nil || len(tasks) != 1 || tasks[0].ID != want {
			t.Fatalf("rotation turn %d: want %s, got %+v, %v", i, want, tasks, err)
		}
	}

	exec(`CREATE FUNCTION reject_turn_commit_for_test() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'reject turn at commit'; END $$;
		CREATE CONSTRAINT TRIGGER reject_turn_commit AFTER UPDATE ON cmp_operation_tenant_dispatch
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_turn_commit_for_test()`)
	if tasks, err := claim(ctx, "rejected-on-commit"); err == nil || len(tasks) != 0 {
		t.Fatalf("failed rotation commit returned a task: %+v, %v", tasks, err)
	}
	exec(`DROP TRIGGER reject_turn_commit ON cmp_operation_tenant_dispatch`)
	var untouched bool
	if err := db.QueryRowContext(ctx, `SELECT status='queued' AND attempts=0 AND first_lease_at IS NULL
		FROM cmp_operation_tasks WHERE id='quiet-second'`).Scan(&untouched); err != nil || !untouched {
		t.Fatalf("rollback retained lease changes: %t %v", untouched, err)
	}
	tasks, err := claim(ctx, "after-rollback")
	if err != nil || len(tasks) != 1 || tasks[0].ID != "quiet-second" {
		t.Fatalf("rotation cursor advanced on rollback: %+v, %v", tasks, err)
	}

	exec(`INSERT INTO cmp_operation_tasks(id,topic,tenant_id,priority,status,attempts,max_attempts,available_at,created_at,updated_at)
		VALUES ('quiet-parallel',$1,'quiet',0,'queued',0,8,now()-interval '1 hour',now(),now())`, topic)
	const replicas = 12
	type result struct {
		tasks []mq.Task
		err   error
	}
	results := make(chan result, replicas)
	var group sync.WaitGroup
	for i := range replicas {
		group.Go(func() {
			tasks, err := claim(ctx, fmt.Sprintf("parallel-%d", i))
			results <- result{tasks: tasks, err: err}
		})
	}
	group.Wait()
	close(results)
	seen := make(map[string]bool)
	for res := range results {
		if res.err != nil || len(res.tasks) != 1 {
			t.Fatalf("parallel claim did not use available capacity: %+v, %v", res.tasks, res.err)
		}
		id := res.tasks[0].ID
		if seen[id] {
			t.Fatalf("duplicate claim: %s", id)
		}
		seen[id] = true
	}
	if !seen["quiet-parallel"] {
		t.Fatal("first wave of shared workers bypassed the quiet tenant")
	}

	lock, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback() }()
	if _, err := lock.ExecContext(ctx, `SELECT 1 FROM cmp_operation_tenant_dispatch WHERE tenant_id='hot' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	claimCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tasks, err = claim(claimCtx, "while-hot-cursor-locked")
	if err != nil || len(tasks) != 1 || tasks[0].TenantID != "hot" {
		t.Fatalf("rotation lock prevented useful work: %+v %v", tasks, err)
	}
}
