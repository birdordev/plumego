package operations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/mq"

	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceOperationAccountCooldown(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, identity.MigrateServiceTokens, identity.MigrateAccounts, identity.MigrateAccountWriteMode,
		inventory.Migrate, Migrate,
	} {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	const token = "fixture-cooldown-worker-operation"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant'),('other');
		INSERT INTO cmp_projects SELECT tenant_id,'project' FROM cmp_tenants;
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
			SELECT tenant_id,'operator','service','fixture','operator' FROM cmp_tenants;
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role)
			SELECT tenant_id,'project','operator','operator' FROM cmp_tenants;
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode) VALUES
			('tenant','shared','project','tencent-cvm','first','100000000001','write_enabled'),
			('tenant','private','project','tencent-cvm','second','100000000002','write_enabled'),
			('other','shared','project','tencent-cvm','third','100000000003','write_enabled');
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
			SELECT tenant_id,account_id,region,'instance',1,now()
			FROM cmp_cloud_accounts CROSS JOIN (VALUES ('ap-first'),('ap-second')) AS r(region);
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,'ins-fixture','fixture','stopped',1 FROM cmp_inventory_scopes;`)
	for _, tenant := range []string{"tenant", "other"} {
		hash := sha256.Sum256([]byte(token + tenant))
		exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
			VALUES ($1,$2,'operator',clock_timestamp()+interval '5 minutes')`, hash[:], tenant)
	}
	firstWorker := NewStore(db)
	secondWorker := NewStore(db).WithTenantRotation()
	submit := func(tenant, account, region string) string {
		t.Helper()
		op, err := firstWorker.Submit(ctx, token+tenant, identity.Scope{Tenant: tenant, Project: "project"}, account+region, 1,
			Input{Account: account, Region: region, AssetID: "ins-fixture", Action: "start"})
		if err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	first := submit("tenant", "shared", "ap-first")
	worked, err := firstWorker.step(ctx, func(context.Context, identity.CloudAccountBinding) (provider.InstanceOperator, error) {
		return nil, &provider.Failure{Kind: provider.Throttled, RetryAfter: 90 * time.Second}
	})
	if err != nil || !worked {
		t.Fatalf("throttled attempt was not recorded: worked=%t err=%v", worked, err)
	}
	var backedOff bool
	if err := db.QueryRowContext(ctx, `SELECT retry_at>clock_timestamp()+interval '80 seconds'
		FROM cmp_operation_account_cooldowns WHERE (tenant_id,account_id)=('tenant','shared')`).Scan(&backedOff); err != nil || !backedOff {
		t.Fatalf("Retry-After was not stored: %t %v", backedOff, err)
	}
	sibling := submit("tenant", "shared", "ap-second")
	unrelated := submit("tenant", "private", "ap-first")
	otherTenant := submit("other", "shared", "ap-first")
	exec(`UPDATE cmp_instance_operations SET status='observing' WHERE operation_id=$1`, sibling)
	exec(`UPDATE cmp_operation_tasks SET available_at=clock_timestamp() WHERE id=$1`, first)
	var due bool
	if err := db.QueryRowContext(ctx, `SELECT q.state='deferred' AND q.issue IS NULL AND q.available_at=c.retry_at
		FROM cmp_operation_queue_snapshot AS q JOIN cmp_operation_account_cooldowns AS c USING (tenant_id,account_id)
		WHERE q.operation_id=$1`, sibling).Scan(&due); err != nil || !due {
		t.Fatalf("queue snapshot did not include the account cooldown: %t %v", due, err)
	}
	reserve := func(store Store, worker string) []mq.Task {
		t.Helper()
		now, err := store.dbTime(ctx)
		if err != nil {
			t.Fatal(err)
		}
		tasks, err := store.reserveWorkerTask(ctx, mq.ReserveOptions{Limit: 5, Topics: []string{topic}, ConsumerID: worker, Lease: time.Minute, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	observer := secondWorker.WithObservationOnly().WithWorkerTenant("tenant")
	if tasks := reserve(observer, "observer"); len(tasks) != 0 {
		t.Fatalf("observer claimed a cooling account: %+v", tasks)
	}
	tasks := reserve(secondWorker, "other-worker")
	if len(tasks) != 1 || tasks[0].ID != otherTenant {
		t.Fatalf("expected another tenant, got %v", tasks)
	}
	tasks = reserve(secondWorker, "other-worker")
	if len(tasks) != 1 || tasks[0].ID != unrelated {
		t.Fatalf("expected another account, got %v", tasks)
	}
	var virgin bool
	if err := db.QueryRowContext(ctx, `SELECT attempts=0 AND first_lease_at IS NULL FROM cmp_operation_tasks WHERE id=$1`, sibling).
		Scan(&virgin); err != nil || !virgin {
		t.Fatalf("cooldown consumed a sibling lease: %t %v", virgin, err)
	}

	lease := tasks[0]
	privateThrottle := operationThrottles{"private": {revision: 1, delay: time.Hour}}
	if err := secondWorker.recordAccountCooldowns(ctx, lease, privateThrottle); err != nil {
		t.Fatal(err)
	}
	expires := func() time.Time {
		t.Helper()
		var expiry time.Time
		err := db.QueryRowContext(ctx, `SELECT retry_at FROM cmp_operation_account_cooldowns
			WHERE (tenant_id,account_id)=('tenant','private')`).Scan(&expiry)
		if err != nil {
			t.Fatal(err)
		}
		return expiry
	}
	initial := expires()
	if err := secondWorker.recordAccountCooldowns(ctx, lease, operationThrottles{"private": {revision: 1, delay: time.Minute}}); err != nil {
		t.Fatal(err)
	}
	if !expires().Equal(initial) {
		t.Fatal("shorter backoff replaced a longer one")
	}
	exec(`UPDATE cmp_cloud_accounts SET credential_revision=2 WHERE (tenant_id,account_id)=('tenant','private')`)
	if err := secondWorker.recordAccountCooldowns(ctx, lease, operationThrottles{"private": {revision: 1, delay: 2 * time.Hour}}); err != nil {
		t.Fatal(err)
	}
	if !expires().Equal(initial) {
		t.Fatal("rotated credential published stale throttle feedback")
	}
	exec(`UPDATE cmp_operation_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, lease.ID)
	if err := secondWorker.recordAccountCooldowns(ctx, lease, operationThrottles{"private": {revision: 2, delay: 2 * time.Hour}}); !errors.Is(err, mq.ErrLeaseLost) {
		t.Fatalf("expired lease result: %v", err)
	}
	if !expires().Equal(initial) {
		t.Fatal("expired lease published throttle feedback")
	}
	exec(`UPDATE cmp_operation_account_cooldowns SET retry_at=clock_timestamp()-interval '1 second' WHERE (tenant_id,account_id)=('tenant','shared')`)
	tasks = reserve(observer, "observer")
	if len(tasks) != 1 || tasks[0].ID != sibling || tasks[0].Attempts != 1 {
		t.Fatalf("cooldown expiry should restore only observation claims: %+v", tasks)
	}
}
