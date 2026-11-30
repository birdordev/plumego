package delivery

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAcceptancePublisherIsolatesTerminalBackfill(t *testing.T) {
	testPublisherIsolatesSlowReceiver(t, PublisherBackfill)
}

func TestAcceptancePublisherIsolatesLiveReceiver(t *testing.T) {
	testPublisherIsolatesSlowReceiver(t, PublisherLive)
}

func testPublisherIsolatesSlowReceiver(t *testing.T, slowLane PublisherLane) {
	t.Helper()
	db, ctx := openDeliveryTestDB(t), t.Context()
	if err := MigrateDeliveryLaneIndex(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('hot'),('quiet');
		INSERT INTO cmp_projects SELECT tenant_id,'project' FROM cmp_tenants;
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		SELECT tenant_id,'operator','service','fixture','operator' FROM cmp_tenants;
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		SELECT tenant_id,'account','project','aws-ec2','fixture/reader',tenant_id||':fixture','write_enabled' FROM cmp_tenants;
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,'account','us-east-1','instance',1,statement_timestamp() FROM cmp_tenants;
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'vm','vm','stopped',1 FROM cmp_inventory_scopes;
		INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,
			region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		SELECT tenant_id,tenant_id,'project','operator',scope_id,'vm',account_id,region,'start','succeeded',tenant_id,
			decode(repeat('00',32),'hex'),1,1,1 FROM cmp_inventory_scopes;`)
	type request struct {
		id, attempt string
		body        []byte
	}
	slow := make(chan request, 2)
	live := make(chan request, 1)
	releaseSlow := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		item := request{id: r.Header.Get("X-Webhook-Delivery"), attempt: r.Header.Get("X-Webhook-Attempt"), body: body}
		if r.URL.Path == "/hot" {
			slow <- item
			if item.attempt == "1" {
				select {
				case <-r.Context().Done():
				case <-releaseSlow:
					w.Header().Set("Retry-After", "60")
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				return
			}
		} else {
			live <- item
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	store := NewStore(db)
	register := func(tenant string) Destination {
		t.Helper()
		dest, err := NewDestination(Config{ID: tenant, Tenant: tenant, Project: "project", Endpoint: server.URL + "/" + tenant,
			Secret: "fixture-event-lane-signing-secret-000"})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Register(ctx, dest); err != nil {
			t.Fatal(err)
		}
		return dest
	}
	from := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	recordSlow := func() {
		exec(`INSERT INTO cmp_instance_operation_events (operation_id,status,recorded_at) VALUES ('hot','succeeded',$1)`, from)
	}
	if slowLane == PublisherBackfill {
		recordSlow()
	}
	hot, quiet := register("hot"), register("quiet")
	if slowLane == PublisherBackfill {
		if count, err := store.BackfillTerminalEvents(ctx, hot, ReceiptCoverage{From: from, Until: from.Add(time.Minute)}, 1); err != nil || count != 1 {
			t.Fatalf("queued = %d, error = %v", count, err)
		}
	} else {
		recordSlow()
	}
	publisher, err := NewPublisher(ctx, store, []Destination{hot, quiet}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	otherLane := PublisherLive
	if slowLane == PublisherLive {
		otherLane = PublisherBackfill
	}
	if worked, err := publisher.step(ctx, otherLane); err != nil || worked {
		t.Fatalf("other lane claimed the slow delivery: worked = %t, error = %v", worked, err)
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- publisher.Run(run) }()
	receive := func(ch <-chan request) request {
		t.Helper()
		select {
		case received := <-ch:
			return received
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for a delivery")
			return request{}
		}
	}
	first := receive(slow)
	exec(`INSERT INTO cmp_instance_operation_events (operation_id,status) VALUES ('quiet','succeeded')`)
	if event := receive(live); event.attempt != "1" || event.id == first.id {
		t.Fatalf("incorrect real-time delivery: id = %q, attempt = %q", event.id, event.attempt)
	}
	close(releaseSlow)
	settledBy := time.NewTimer(5 * time.Second)
	defer settledBy.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		var settled bool
		if err := db.QueryRowContext(ctx, `SELECT count(*)=2 AND bool_and(
			CASE WHEN sink_id='hot' THEN http_status IS NOT DISTINCT FROM 503 AND lease_token IS NULL ELSE delivered_at IS NOT NULL END)
			FROM cmp_operation_event_outbox`).Scan(&settled); err != nil {
			t.Fatal(err)
		}
		if settled {
			break
		}
		select {
		case <-poll.C:
		case <-settledBy.C:
			t.Fatal("the live acknowledgement and backfill retry were not committed")
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(sendTimeout + 5*time.Second):
		t.Fatal("publisher did not stop after cancellation")
	}
	var historical, delivered bool
	if err := db.QueryRowContext(ctx, `SELECT is_terminal_backfill,delivered_at IS NOT NULL
		FROM cmp_operation_event_outbox WHERE (sink_id,public_id)=('hot',$1::uuid)`, first.id).Scan(&historical, &delivered); err != nil || historical != (slowLane == PublisherBackfill) || delivered {
		t.Fatalf("delivery lost its class on retry: historical = %t, delivered = %t, error = %v", historical, delivered, err)
	}
	exec(`UPDATE cmp_operation_event_outbox SET available_at=clock_timestamp() WHERE sink_id='hot'`)
	if worked, err := publisher.step(ctx, otherLane); err != nil || worked {
		t.Fatalf("other lane claimed the retry: worked = %t, error = %v", worked, err)
	}
	if worked, err := publisher.step(ctx, slowLane); err != nil || !worked {
		t.Fatalf("retry failed: worked = %t, error = %v", worked, err)
	}
	if retried := receive(slow); retried.id != first.id || retried.attempt != "2" || !bytes.Equal(retried.body, first.body) {
		t.Fatalf("retry changed identity or content: id = %q, attempt = %q", retried.id, retried.attempt)
	}
}
