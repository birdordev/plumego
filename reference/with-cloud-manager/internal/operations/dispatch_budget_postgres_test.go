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

func TestAcceptanceOperationDispatchBudget(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	for _, migrate := range []func(context.Context, *sql.DB) error{
		identity.Migrate, identity.MigrateServiceTokens, identity.MigrateAccounts, identity.MigrateAccountWriteMode,
		inventory.Migrate, Migrate,
	} {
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
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','operator','service','fixture','operator');
		INSERT INTO cmp_memberships (tenant_id,project_id,principal_id,role) VALUES ('tenant','project','operator','operator');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
			VALUES ('tenant','account','project','tencent-cvm','fixture/ref','100000000001','write_enabled');
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
			VALUES ('tenant','account','ap-first','instance',1,now());
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
			SELECT scope_id,asset,asset,'stopped',1 FROM cmp_inventory_scopes
			CROSS JOIN (VALUES ('ins-first'),('ins-second'),('ins-later')) AS v(asset);
		INSERT INTO cmp_operation_dispatch_budgets(provider,tenant_id,account_id,region,action,min_interval_ms) VALUES
			('tencent-cvm','','','*','',60000),
			('tencent-cvm','tenant','','*','',60000),
			('tencent-cvm','tenant','account','*','',60000),
			('tencent-cvm','tenant','account','ap-first','',60000),
			('tencent-cvm','tenant','account','ap-first','start',120000),
			('tencent-cvm','tenant','account','ap-second','start',60000),
			('tencent-cvm','tenant','account','ap-first','stop',60000),
			('tencent-cvm','other','account','ap-first','start',60000),
			('tencent-cvm','tenant','other','ap-first','start',60000),
			('huawei-ecs','tenant','account','ap-first','start',60000);
		UPDATE cmp_operation_dispatch_budgets SET next_at=statement_timestamp()+interval '1 hour'
		WHERE provider='huawei-ecs' OR tenant_id='other' OR account_id='other' OR region='ap-second' OR action='stop';`)
	const token = "fixture-dispatch-budget-operator"
	digest := sha256.Sum256([]byte(token))
	exec(`INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','operator',statement_timestamp()+interval '15 minutes')`, digest[:])
	store := NewStore(db).WithTenantRotation()
	submit := func(asset string) Operation {
		t.Helper()
		op, err := store.Submit(ctx, token, identity.Scope{Tenant: "tenant", Project: "project"}, asset, 1,
			Input{Account: "account", Region: "ap-first", AssetID: asset, Action: "start"})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	first, second := submit("ins-first"), submit("ins-second")
	claim := func(consumer string) []mq.Task {
		t.Helper()
		now, err := store.dbTime(ctx)
		if err != nil {
			t.Fatal(err)
		}
		tasks, err := store.reserveWorkerTask(ctx, mq.ReserveOptions{
			Topics: []string{topic}, Limit: 1, ConsumerID: consumer, Now: now, Lease: time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	left, right := claim("worker-one"), claim("worker-two")
	if len(left) != 1 || len(right) != 1 || left[0].ID == right[0].ID {
		t.Fatalf("expected two leases before dispatch: %+v %+v", left, right)
	}
	t.Run("read_budget_fences_and_sharing", func(t *testing.T) {
		exec(`INSERT INTO cmp_operation_read_budgets(provider,api_class,min_interval_ms)
			VALUES ('tencent-cvm','preflight',60000)`)
		binding, err := identity.NewStore(db).CloudAccountBinding(ctx, "tenant", "account")
		if err != nil {
			t.Fatal(err)
		}
		target := operationTarget{account: "account", region: "ap-first", action: "start", binding: binding, preflight: true}
		oldLease := left[0]
		oldLease.LeaseOwner = "replaced"
		if _, _, err := store.reserveReadRequest(ctx, oldLease, target, "preflight"); !errors.Is(err, mq.ErrLeaseLost) {
			t.Fatalf("replaced lease admitted an outbound read: %v", err)
		}
		oldCredential := target
		oldCredential.binding.Revision++
		if _, _, err := store.reserveReadRequest(ctx, left[0], oldCredential, "preflight"); !errors.Is(err, mq.ErrLeaseLost) {
			t.Fatalf("stale credential admitted an outbound read: %v", err)
		}
		if _, delay, err := store.reserveReadRequest(ctx, left[0], target, "preflight"); err != nil || delay != 0 {
			t.Fatalf("denied scope consumed the live read budget: %s %v", delay, err)
		}
		if due, delay, err := NewStore(db).reserveReadRequest(ctx, right[0], target, "preflight"); err != nil || due.IsZero() || delay < 50*time.Second {
			t.Fatalf("different replica did not share read budget state: %s %s %v", due, delay, err)
		}
	})
	type attempt struct {
		id    string
		sends int
		err   error
	}
	dispatch := func(task mq.Task) attempt {
		client := &fixtureOperator{}
		_, err := store.process(ctx, task, func(context.Context, operationTarget) (provider.InstanceOperator, error) {
			return client, nil
		})
		return attempt{id: task.ID, sends: client.sends, err: err}
	}
	start := make(chan struct{})
	results := make(chan attempt, 2)
	for _, task := range []mq.Task{left[0], right[0]} {
		go func() {
			<-start
			results <- dispatch(task)
		}()
	}
	close(start)
	var sends int
	var deferred string
	for range 2 {
		result := <-results
		sends += result.sends
		if errors.Is(result.err, errDispatchDeferred) {
			deferred = result.id
		} else if result.err != nil {
			t.Fatal(result.err)
		}
	}
	if sends != 1 || (deferred != first.ID && deferred != second.ID) {
		t.Fatalf("concurrent dispatch count=%d, deferred id=%q", sends, deferred)
	}
	var deferredWithoutAttempt bool
	if err := db.QueryRowContext(ctx, `SELECT o.status='queued' AND t.status='queued' AND t.attempts=0
		AND t.lease_owner IS NULL AND q.state='deferred' AND q.available_at>statement_timestamp()+interval '100 seconds'
		AND NOT EXISTS (SELECT 1 FROM cmp_instance_operation_events WHERE operation_id=$1 AND status='applying')
		FROM cmp_instance_operations AS o JOIN cmp_operation_tasks AS t ON t.id=o.operation_id
		JOIN cmp_operation_queue_snapshot AS q USING (operation_id) WHERE o.operation_id=$1`, deferred).
		Scan(&deferredWithoutAttempt); err != nil || !deferredWithoutAttempt {
		t.Fatalf("deferred operation was armed or consumed an attempt: %t %v", deferredWithoutAttempt, err)
	}
	later := submit("ins-later")
	if tasks := claim("while-blocked"); len(tasks) != 0 {
		t.Fatalf("the queue claimed another budget-blocked task: %+v", tasks)
	}
	var consumed int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_dispatch_budgets
		WHERE next_at BETWEEN statement_timestamp() AND statement_timestamp()+interval '5 minutes'`).Scan(&consumed); err != nil || consumed != 5 {
		t.Fatalf("expected all five matching rules to be advanced: count=%d err=%v", consumed, err)
	}

	exec(`UPDATE cmp_operation_dispatch_budgets SET next_at='-infinity'
		WHERE next_at<statement_timestamp()+interval '5 minutes'`)
	// Simulate the deferred task reaching its retry time. Resetting budgets does not move scheduled tasks earlier.
	exec(`UPDATE cmp_operation_tasks SET available_at=created_at WHERE id=$1`, deferred)
	reclaimed := claim("rollback-worker")
	if len(reclaimed) != 1 || reclaimed[0].ID != deferred || reclaimed[0].Attempts != 1 {
		t.Fatalf("unexpected resumed lease: %+v", reclaimed)
	}
	exec(`CREATE FUNCTION reject_dispatch_commit_for_test() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'reject dispatch commit'; END $$;
		CREATE CONSTRAINT TRIGGER reject_dispatch_commit AFTER INSERT ON cmp_instance_operation_events
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (NEW.status='applying')
		EXECUTE FUNCTION reject_dispatch_commit_for_test()`)
	if result := dispatch(reclaimed[0]); result.err == nil || result.sends != 0 {
		t.Fatalf("failed dispatch commit sent a provider request: %+v", result)
	}
	exec(`DROP TRIGGER reject_dispatch_commit ON cmp_instance_operation_events`)
	if tasks := claim("unspent-budget"); len(tasks) != 1 || tasks[0].ID != later.ID {
		t.Fatalf("commit failure consumed the available budget: %+v", tasks)
	} else if result := dispatch(tasks[0]); result.err != nil || result.sends != 1 {
		t.Fatalf("available budget could not be used: %+v", result)
	}
}
