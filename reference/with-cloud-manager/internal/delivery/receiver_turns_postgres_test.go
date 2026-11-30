package delivery

import (
	"database/sql"
	"errors"
	"testing"
)

func TestAcceptancePublisherRotatesReadyReceivers(t *testing.T) {
	db, ctx := openDeliveryTestDB(t), t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	seedReceiverTurns(t, db)
	store := NewStore(db)
	exec(`INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,
			region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		SELECT label,'tenant','project','operator',scope_id,'vm','account','us-east-1','start','succeeded',label,
			decode(repeat('00',32),'hex'),1,1,1
		FROM cmp_inventory_scopes CROSS JOIN (VALUES ('op-a'),('op-b'),('op-c')) AS ops(label);
		INSERT INTO cmp_instance_operation_events (operation_id,status)
		SELECT operation_id,'succeeded' FROM cmp_instance_operations ORDER BY operation_id;
		UPDATE cmp_operation_event_outbox SET available_at=statement_timestamp()-interval '1 minute' WHERE sink_id='a-hot';`)
	claimFor := func(expected string, receivers ...string) claim {
		t.Helper()
		c, err := store.claim(ctx, receivers, PublisherLive)
		if err != nil || c.sink != expected {
			t.Fatalf("claimed receiver %q, want %q, error = %v", c.sink, expected, err)
		}
		return c
	}
	finish := func(c claim) {
		t.Helper()
		if ok, err := store.settle(ctx, c, settlement{state: "delivered", httpStatus: 204}); err != nil || !ok {
			t.Fatalf("settle %s: %t, %v", c.sink, ok, err)
		}
	}
	type result struct {
		claim claim
		err   error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			c, err := store.claim(ctx, []string{"a-hot"}, PublisherLive)
			results <- result{c, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, sql.ErrNoRows) {
		t.Fatalf("receiver had more than one effective lease: %v, %v", first.err, second.err)
	}
	quiet := claimFor("b-quiet", "a-hot", "b-quiet")
	if _, err := store.claim(ctx, []string{"a-hot", "b-quiet"}, PublisherLive); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("blocked receivers were still eligible: %v", err)
	}
	finish(first.claim)
	finish(quiet)
	finish(claimFor("a-hot", "a-hot"))
	finish(claimFor("b-quiet", "a-hot", "b-quiet"))
}

func seedReceiverTurns(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant');
		INSERT INTO cmp_projects VALUES ('tenant','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','operator','service','fixture','operator');
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		VALUES ('tenant','account','project','aws-ec2','fixture/reader','fixture','write_enabled');
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		VALUES ('tenant','account','us-east-1','instance',1,statement_timestamp());
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'vm','vm','stopped',1 FROM cmp_inventory_scopes;`)
	store := NewStore(db)
	for _, id := range []string{"a-hot", "b-quiet"} {
		dest, err := NewDestination(Config{ID: id, Tenant: "tenant", Project: "project", Endpoint: "https://fixture.example.invalid/" + id,
			Secret: "fixture-event-turn-signing-secret-000"})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Register(ctx, dest); err != nil {
			t.Fatal(err)
		}
	}
}
