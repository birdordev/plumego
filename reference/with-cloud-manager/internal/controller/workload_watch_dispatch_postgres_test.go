package controller

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
)

func TestAcceptanceWorkloadWatchIsolatesCloudAccountsAcrossReplicas(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	for _, migrate := range []func(context.Context, *sql.DB) error{identity.Migrate, inventory.Migrate, Migrate} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_tenants VALUES ('tenant'),('other');
		INSERT INTO cmp_projects VALUES ('tenant','project'),('other','project');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode) VALUES
			('tenant','hot','project','tencent-cvm','profile/hot','tencent-hot','read_only'),
			('tenant','cold','project','alibaba-ecs','profile/cold','alibaba-cold','read_only'),
			('other','hot','project','huawei-ecs','profile/other','huawei-other','read_only');
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
		SELECT 'tenant','hot',CASE WHEN n%2=0 THEN 'ap-guangzhou' ELSE 'ap-shanghai' END,
			'kubernetes-workload-watch','hot-'||n,60,statement_timestamp()-(30-n)*interval '1 minute'
		FROM generate_series(1,8) AS n;
		INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds,next_at) VALUES
			('tenant','cold','cn-hangzhou','kubernetes-workload-watch','healthy',60,statement_timestamp()-interval '2 minutes'),
			('other','hot','cn-north-4','kubernetes-workload-watch','different-tenant',60,statement_timestamp()-interval '1 minute'),
			('tenant','hot','ap-guangzhou','instance','',60,statement_timestamp()-interval '1 minute')`); err != nil {
		t.Fatal(err)
	}
	primary, secondary := NewStore(db), NewStore(db)
	claim := func(store Store, target string) job {
		t.Helper()
		j, err := store.claim(ctx, time.Minute, workloadWatchPool)
		if err != nil || j.task.TargetID != target {
			t.Fatalf("claim target=%q, want %q: %v", j.task.TargetID, target, err)
		}
		return j
	}
	var observations int
	observed := primary.WithDispatchObserver(func(event DispatchObservation) {
		observations++
		var dueAt, expiry time.Time
		var fence int64
		err := db.QueryRowContext(ctx, "SELECT next_at,lease_until,fence FROM cmp_inventory_schedules WHERE schedule_id=$1",
			event.ScheduleID).Scan(&dueAt, &expiry, &fence)
		if err != nil || event.Fence != fence || !event.DueAt.Equal(dueAt) || event.ClaimedAt.Before(dueAt) ||
			!event.ClaimedAt.Add(time.Minute).Equal(expiry) || event.Account != "hot" || event.Kind != WorkloadWatchScheduleKind {
			t.Fatalf("watch evidence did not match the committed lease: %+v %v", event, err)
		}
	})
	first := claim(observed, "hot-1")
	second := claim(secondary, "hot-2")
	healthy := claim(primary, "healthy")
	other := claim(secondary, "different-tenant")
	if _, err := observed.claim(ctx, time.Minute, workloadWatchPool); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("saturated account admitted another watch across regions: %v", err)
	}
	if observations != 1 {
		t.Fatalf("expected one observation for one committed claim, got %d", observations)
	}
	normal, err := secondary.claim(ctx, time.Minute, inventoryPool)
	if err != nil || normal.task.Key.Account != "hot" || normal.task.ScheduleKind != "instance" {
		t.Fatalf("active watches blocked the ordinary pool: %+v %v", normal.task, err)
	}
	if err := secondary.release(ctx, normal, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE cmp_inventory_schedules SET lease_until=clock_timestamp()-interval '1 second' WHERE schedule_id=$1", first.id); err != nil {
		t.Fatal(err)
	}
	current := claim(secondary, "hot-1")
	if current.fence <= first.fence {
		t.Fatal("expired watch was reclaimed without a new fence")
	}
	if err := primary.release(ctx, first, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := primary.claim(ctx, time.Minute, workloadWatchPool); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale release freed the current account slot: %v", err)
	}
	for _, j := range []job{current, second} {
		if err := primary.finish(ctx, j, attemptResult{outcome: "success", delay: time.Minute}, nil); err != nil {
			t.Fatal(err)
		}
	}

	const replicas = 12
	type outcome struct {
		j   job
		err error
	}
	start, results := make(chan struct{}), make(chan outcome, replicas)
	var workers sync.WaitGroup
	for range replicas {
		workers.Go(func() {
			<-start
			j, err := NewStore(db).claim(ctx, time.Minute, workloadWatchPool)
			results <- outcome{j: j, err: err}
		})
	}
	close(start)
	workers.Wait()
	close(results)
	var claimed int
	for result := range results {
		if errors.Is(result.err, sql.ErrNoRows) {
			continue
		}
		if result.err != nil || result.j.task.Key.Tenant != "tenant" || result.j.task.Key.Account != "hot" {
			t.Fatalf("concurrent watch claim yielded %+v, %v", result.j.task, result.err)
		}
		claimed++
	}
	if claimed < 1 || claimed > 2 {
		t.Fatalf("the replicas claimed %d slots for one account", claimed)
	}
	if claimed == 1 {
		j, err := primary.claim(ctx, time.Minute, workloadWatchPool)
		if err != nil || j.task.Key.Account != "hot" {
			t.Fatalf("the missed slot could not be claimed: %+v %v", j.task, err)
		}
	}
	if _, err := secondary.claim(ctx, time.Minute, workloadWatchPool); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("another replica exceeded the account limit after racing claims: %v", err)
	}
	for _, ready := range []job{healthy, other} {
		if err := primary.release(ctx, ready, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_inventory_schedules (tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
		SELECT tenant_id,account_id,region_override,kind,sibling,interval_seconds,next_at+seconds*interval '1 second'
		FROM cmp_inventory_schedules CROSS JOIN (VALUES ('cn-beijing','locked-sibling',1),('cn-shanghai','available-sibling',2))
			AS additional(region_override,sibling,seconds) WHERE schedule_id=$1`, healthy.id); err != nil {
		t.Fatal(err)
	}
	lock, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback() }()
	if _, err := lock.ExecContext(ctx, `SELECT schedule_id FROM cmp_inventory_schedules
		WHERE schedule_id=$1 OR target_id='locked-sibling' FOR UPDATE`, healthy.id); err != nil {
		t.Fatal(err)
	}
	claim(secondary, "available-sibling")
	claim(secondary, "different-tenant")
}
