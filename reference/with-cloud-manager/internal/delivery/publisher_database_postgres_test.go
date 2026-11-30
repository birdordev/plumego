package delivery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptancePublisherRecoversDatabaseWithoutResending(t *testing.T) {
	db := openDeliveryTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	seedReceiverTurns(t, db)
	if err := MigrateDeliveryLaneIndex(ctx, db); err != nil {
		t.Fatal(err)
	}
	var sends atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		if r.Header.Get("X-Webhook-Attempt") != "1" {
			t.Error("the receiver got another delivery attempt")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	destination, err := NewDestination(Config{
		ID: "recovery", Tenant: "tenant", Project: "project", Endpoint: server.URL,
		Secret: "fixture-event-recovery-signing-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(db)
	if err := store.Register(ctx, destination); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,
			region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		SELECT 'recovery','tenant','project','operator',scope_id,'vm',account_id,region,'start','succeeded','recovery',
			decode(repeat('00',32),'hex'),1,1,1 FROM cmp_inventory_scopes;
		INSERT INTO cmp_instance_operation_events (operation_id,status) VALUES ('recovery','succeeded');
		CREATE SEQUENCE fixture_claim_fault;
		CREATE SEQUENCE fixture_settle_fault;
		CREATE TABLE fixture_database_faults (claim boolean NOT NULL,settle boolean NOT NULL);
		INSERT INTO fixture_database_faults VALUES (true,true);
		CREATE FUNCTION fixture_fail_delivery() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.lease_token IS NOT NULL AND (SELECT claim FROM fixture_database_faults) THEN
				PERFORM nextval('fixture_claim_fault');
				PERFORM pg_terminate_backend(pg_backend_pid());
			END IF;
			IF NEW.delivered_at IS NOT NULL AND (SELECT settle FROM fixture_database_faults) THEN
				PERFORM nextval('fixture_settle_fault');
				RAISE EXCEPTION 'fixture read-only promotion window' USING ERRCODE='25006';
			END IF;
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER fixture_fail_delivery BEFORE UPDATE ON cmp_operation_event_outbox
			FOR EACH ROW WHEN (NEW.sink_id='recovery') EXECUTE FUNCTION fixture_fail_delivery();`)

	publisher, err := NewPublisher(ctx, store, []Destination{destination}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = publisher.RunLane(run, PublisherLive)
	}()
	defer func() {
		stop()
		<-done
	}()
	waitFor := func(query string) {
		t.Helper()
		poll := time.NewTicker(20 * time.Millisecond)
		defer poll.Stop()
		for {
			var ok bool
			if err := db.QueryRowContext(ctx, query).Scan(&ok); err != nil {
				t.Fatal(err)
			}
			if ok {
				return
			}
			select {
			case <-done:
				t.Fatalf("publisher exited during recovery: %v", runErr)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for database condition: %s", query)
			case <-poll.C:
			}
		}
	}
	waitFor(`SELECT is_called FROM fixture_claim_fault`)
	if sends.Load() != 0 {
		t.Fatal("the publisher sent while it could not claim a lease")
	}
	exec(`UPDATE fixture_database_faults SET claim=false`)
	waitFor(`SELECT is_called FROM fixture_settle_fault`)
	exec(`UPDATE fixture_database_faults SET settle=false`)
	waitFor(`SELECT delivered_at IS NOT NULL AND lease_token IS NULL AND attempts=1 AND http_status=204
		FROM cmp_operation_event_outbox WHERE sink_id='recovery'`)
	if sends.Load() != 1 {
		t.Fatalf("receiver got %d sends, want one", sends.Load())
	}
	stop()
	select {
	case <-done:
		if runErr != nil {
			t.Fatal(runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publisher did not stop after cancellation")
	}
}
