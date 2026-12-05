package operations

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"
	mqstore "github.com/birdordev/plumego/x/messaging/mq/store"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type workerPoolFixture struct {
	t  *testing.T
	db *sql.DB
}

func prepareWorkerPoolFixture(t *testing.T) workerPoolFixture {
	t.Helper()
	ctx, db := t.Context(), dbtest.Open(t)
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, identity.MigrateAccounts, inventory.Migrate, Migrate, MigrateWorkerTenantIndexes,
	} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	fixture := workerPoolFixture{t: t, db: db}
	fixture.exec(`INSERT INTO cmp_tenants VALUES ('hot'),('quiet');
		INSERT INTO cmp_projects SELECT tenant_id,'project' FROM cmp_tenants;
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			SELECT tenant_id,'operator','service','fixture','operator' FROM cmp_tenants;
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity)
			SELECT tenant_id,'account','project','tencent-cvm','fixture',tenant_id FROM cmp_tenants;
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
			SELECT tenant_id,'account','region','instance',1,now() FROM cmp_tenants;`)
	return fixture
}

func (f workerPoolFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.t.Context(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f workerPoolFixture) seed(tenant, id, action string, count, priority int, available time.Time) {
	f.t.Helper()
	f.exec(`WITH assets AS (
			INSERT INTO cmp_inventory_objects(scope_id,external_id,name,status,seen_generation)
				SELECT scope_id,$2||'-'||n,'fixture','running',1
				FROM cmp_inventory_scopes CROSS JOIN generate_series(1,$4::integer) AS n WHERE tenant_id=$1
				RETURNING scope_id,external_id
		), operations AS (
			INSERT INTO cmp_instance_operations(operation_id,tenant_id,project_id,principal_id,scope_id,external_id,
				account_id,region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision,created_at,updated_at)
			SELECT external_id,$1,'project','operator',scope_id,external_id,'account','region',$3,'queued',external_id,
				decode(repeat('00',32),'hex'),1,1,1,$6,$6 FROM assets RETURNING operation_id
		)
		INSERT INTO cmp_operation_tasks(id,topic,tenant_id,priority,status,attempts,max_attempts,available_at,created_at,updated_at)
			SELECT operation_id,$7,$1,$5,'queued',0,8,$6,$6,$6 FROM operations`,
		tenant, id, action, count, priority, available, topic)
}

func TestAcceptanceOperationWorkerPools(t *testing.T) {
	fixture := prepareWorkerPoolFixture(t)
	ctx, db := t.Context(), fixture.db
	exec, seed := fixture.exec, fixture.seed
	legacy := NewStore(db)
	now, err := legacy.dbTime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seed("hot", "older-long", "delete", 1000, 100, now.Add(-time.Hour))
	seed("hot", "short", "start", 3, 10, now)
	seed("quiet", "quiet-short", "reboot", 2, 1, now)
	seed("quiet", "quiet-long", "delete", 3, 1, now)
	pool := func(store Store, name string) Store {
		t.Helper()
		configured, err := store.WithWorkerPool(name)
		if err != nil {
			t.Fatal(err)
		}
		return configured
	}
	short := pool(legacy, "short").WithTenantRotation()
	long := pool(legacy.WithTenantRotation(), "long")
	claim := func(store Store, at time.Time, consumer string) []mq.Task {
		t.Helper()
		tasks, err := store.reserveWorkerTask(ctx, mq.ReserveOptions{
			Topics: []string{topic}, Limit: 1, Now: at, ConsumerID: consumer, Lease: time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	firstLong := claim(long, now, "long")
	if len(firstLong) != 1 || firstLong[0].ID != "older-long-1" {
		t.Fatalf("long pool reservation: %+v", firstLong)
	}
	for _, turn := range []struct {
		longIDs []string
		shortID string
	}{
		{nil, "short-1"},
		{[]string{"quiet-long-1"}, "quiet-short-1"},
		{[]string{"older-long-10", "quiet-long-2"}, "short-2"},
		{[]string{"older-long-100", "quiet-long-3"}, "quiet-short-2"},
	} {
		for _, id := range turn.longIDs {
			if tasks := claim(long, now, "long"); len(tasks) != 1 || tasks[0].ID != id {
				t.Fatalf("long pool changed its tenant order: want %s, got %+v", id, tasks)
			}
		}
		if tasks := claim(short, now, "short"); len(tasks) != 1 || tasks[0].ID != turn.shortID {
			t.Fatalf("long pool activity changed short-pool tenant order: want %s, got %+v", turn.shortID, tasks)
		}
	}
	hotShort := claim(short.WithWorkerTenant("hot"), now, "hot-short")
	if len(hotShort) != 1 || hotShort[0].TenantID != "hot" || hotShort[0].ID != "short-3" {
		t.Fatalf("dedicated short worker crossed scope: %+v", hotShort)
	}
	if tasks := claim(short.WithWorkerTenant("hot"), now, "hot-short-idle"); len(tasks) != 0 {
		t.Fatalf("dedicated short worker crossed an active lease or pool: %+v", tasks)
	}
	observing := short.WithObservationOnly().WithWorkerTenant("hot")
	if tasks := claim(observing, now.Add(time.Minute+time.Microsecond), "read-only"); len(tasks) != 0 {
		t.Fatalf("observer reclaimed an undispatched operation: %+v", tasks)
	}
	exec(`UPDATE cmp_instance_operations SET status='observing' WHERE operation_id=$1`, hotShort[0].ID)
	exec(`INSERT INTO cmp_operation_account_cooldowns(tenant_id,account_id,retry_at)
		VALUES ('hot','account',statement_timestamp()+interval '1 minute')`)
	if tasks := claim(observing, now.Add(time.Minute+time.Microsecond), "cooled"); len(tasks) != 0 {
		t.Fatalf("observer ignored an active account cooldown: %+v", tasks)
	}
	exec(`DELETE FROM cmp_operation_account_cooldowns WHERE tenant_id='hot'`)
	recovered := claim(observing, now.Add(time.Minute+time.Microsecond), "recovered")
	if len(recovered) != 1 || recovered[0].ID != hotShort[0].ID || recovered[0].Attempts != 2 {
		t.Fatalf("observer did not recover the matching lease: %+v", recovered)
	}
	if err := legacy.queue.Ack(ctx, hotShort[0].ID, hotShort[0].LeaseOwner, now); !errors.Is(err, mq.ErrLeaseLost) {
		t.Fatalf("stale owner acknowledged a recovered task: %v", err)
	}
	if tasks := claim(legacy, now, "legacy"); len(tasks) != 1 || !strings.HasPrefix(tasks[0].ID, "older-long-") || tasks[0].ID == firstLong[0].ID {
		t.Fatalf("unscoped worker could not continue draining the original queue: %+v", tasks)
	}

	seed("quiet", "expired-short", "stop", 1, 0, now)
	seed("quiet", "expired-long", "delete", 1, 0, now)
	exec(`UPDATE cmp_operation_tasks SET expires_at=$1 WHERE id IN ('expired-short-1','expired-long-1')`, now)
	claim(short, now, "inline-expiry")
	var expiredShort, expiredLong string
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT status FROM cmp_operation_tasks WHERE id='expired-short-1'),
		(SELECT status FROM cmp_operation_tasks WHERE id='expired-long-1')`).Scan(&expiredShort, &expiredLong); err != nil {
		t.Fatal(err)
	}
	if expiredShort != "expired" || expiredLong != "queued" {
		t.Fatalf("inline expiration crossed pools: %s %s", expiredShort, expiredLong)
	}
	n, err := short.queue.ExpireBatch(ctx, mqstore.ExpirationOptions{Limit: 1, Now: now})
	if err != nil || n != 0 {
		t.Fatalf("short batch expiration touched long pool: %d %v", n, err)
	}
	n, err = long.queue.ExpireBatch(ctx, mqstore.ExpirationOptions{Limit: 1, Now: now})
	if err != nil || n != 1 {
		t.Fatalf("long batch expiration missed its task: %d %v", n, err)
	}
	seed("quiet", "future-short", "start", 1, 0, now.Add(time.Hour))
	seed("quiet", "future-long", "delete", 1, 0, now.Add(2*time.Hour))
	for _, tc := range []struct {
		store Store
		want  time.Time
	}{{short, now.Add(time.Hour)}, {long, now.Add(2 * time.Hour)}} {
		at, err := tc.store.queue.NextAvailable(ctx, []string{topic}, now.Add(10*time.Minute))
		if err != nil || !at.Equal(tc.want) {
			t.Fatalf("next available crossed pools: got %s %v, want %s", at, err, tc.want)
		}
	}

	seed("quiet", "capture", "start", 1, 1, now)
	seed("quiet", "capture-sibling", "start", 1, 100, now)
	seed("quiet", "capture-expiring", "start", 2, 10, now)
	exec(`UPDATE cmp_operation_tasks SET expires_at=$1 WHERE id LIKE 'capture-expiring-%'`, now)
	targeted := func(tenant, id string) Store {
		t.Helper()
		store, err := short.WithWorkerTenant(tenant).WithInstanceOperationObserver(id, "start",
			func(_ identity.Scope, _ Operation, _ string, client provider.InstanceOperator) provider.InstanceOperator {
				return client
			})
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	if tasks := claim(targeted("hot", "capture-1"), now, "other-tenant"); len(tasks) != 0 {
		t.Fatalf("targeted worker crossed tenant: %+v", tasks)
	}
	if tasks := claim(targeted("hot", "older-long-1"), now.Add(2*time.Minute), "other-pool"); len(tasks) != 0 {
		t.Fatalf("targeted worker crossed pool: %+v", tasks)
	}
	worker := targeted("quiet", "capture-1")
	if tasks := claim(worker, now, "capture"); len(tasks) != 1 || tasks[0].ID != "capture-1" {
		t.Fatalf("targeted worker claimed a different task: %+v", tasks)
	}
	if tasks := claim(worker, now, "capture-duplicate"); len(tasks) != 0 {
		t.Fatalf("targeted worker crossed an active lease: %+v", tasks)
	}
	if tasks := claim(worker, now.Add(time.Minute+time.Microsecond), "capture-takeover"); len(tasks) != 1 || tasks[0].ID != "capture-1" || tasks[0].Attempts != 2 {
		t.Fatalf("targeted worker did not reclaim its expired lease: %+v", tasks)
	}
	if tasks := claim(targeted("quiet", "capture-expiring-1"), now, "capture-expiration"); len(tasks) != 0 {
		t.Fatalf("targeted worker reserved an expired task: %+v", tasks)
	}
	var sibling, expiredTarget, expiredSibling string
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT status FROM cmp_operation_tasks WHERE id='capture-sibling-1'),
		(SELECT status FROM cmp_operation_tasks WHERE id='capture-expiring-1'),
		(SELECT status FROM cmp_operation_tasks WHERE id='capture-expiring-2')`).Scan(&sibling, &expiredTarget, &expiredSibling); err != nil {
		t.Fatal(err)
	}
	if sibling != "queued" || expiredTarget != "expired" || expiredSibling != "queued" {
		t.Fatalf("targeted worker crossed the approved task: %s %s %s", sibling, expiredTarget, expiredSibling)
	}
}
