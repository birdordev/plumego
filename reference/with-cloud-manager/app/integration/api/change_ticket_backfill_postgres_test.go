package apitest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/app"
	"with-cloud-manager/app/services/events"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceChangeTicketBackfill(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := app.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedTicketBackfill(t, db)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const secret = "fixture-ticket-backfill-shared-secret"
	delivered := make(chan string, 5)
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 8193))
		var event struct {
			ID          string `json:"id"`
			OperationID string `json:"operation_id"`
			Tenant      string `json:"tenant"`
			Project     string `json:"project"`
			Type        string `json:"type"`
		}
		signature := "v1=" + webhook.SignV1(secret, r.Header.Get("X-Webhook-Timestamp"), body)
		if err != nil || json.Unmarshal(body, &event) != nil || event.Tenant != "tenant" || event.Project != "project" ||
			event.Type != "change.ticket.requested" || r.Header.Get("X-Webhook-Signature") != signature ||
			r.Header.Get("X-Webhook-Delivery") != event.ID {
			t.Error("backfilled ticket event did not match its signed scope and identity")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		delivered <- event.OperationID
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	base := delivery.Config{ID: "original", Tenant: "tenant", Project: "project", Endpoint: receiver.URL,
		Secret: secret, IncludeChangeTickets: true}
	original := base
	original.IncludeAdmissions = true
	configs := []delivery.Config{original}
	for _, id := range []string{"recovery", "secondary", "disabled", "plain"} {
		cfg := base
		cfg.ID = id
		cfg.Endpoint += "/" + id
		cfg.IncludeChangeTickets = id != "plain"
		configs = append(configs, cfg)
	}
	profile := filepath.Join(t.TempDir(), "destinations.json")
	raw, err := json.Marshal(configs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(out io.Writer, args ...string) error {
		t.Helper()
		if !app.ValidCommand(args) {
			t.Fatalf("unregistered event command: %v", args)
		}
		return events.RunEventCommand(ctx, db, args, profile, nil, out)
	}
	runOK := func(args ...string) {
		t.Helper()
		if err := run(io.Discard, args...); err != nil {
			t.Fatal(err)
		}
	}
	runOK("event-register", "original")
	exec(`INSERT INTO cmp_instance_operation_events (operation_id,status)
		VALUES ('reuse','awaiting_approval'),('reuse','awaiting_approval')`)
	var paired int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_operation_event_outbox AS a
		JOIN cmp_operation_event_outbox AS ticket ON (a.sink_id,a.admission_sequence)=(ticket.sink_id,ticket.sequence)
		JOIN cmp_instance_operation_events AS event ON event.event_id=a.admission_sequence
		WHERE a.sink_id='original' AND event.operation_id='reuse' AND a.event_type='operation.admission.accepted'
		  AND ticket.event_type='change.ticket.requested' AND a.public_id<>ticket.public_id`).Scan(&paired); err != nil || paired != 1 {
		t.Fatalf("one admission and one ticket should share the first event source: %d, %v", paired, err)
	}
	exec(`UPDATE cmp_operation_event_outbox SET delivered_at=clock_timestamp() WHERE sink_id='original'`)
	for _, id := range []string{"recovery", "secondary", "disabled", "plain"} {
		runOK("event-register", id)
	}
	runOK("event-disable", "disabled")
	for _, id := range []string{"disabled", "plain"} {
		if err := run(io.Discard, "event-backfill-tickets", id); !errors.Is(err, delivery.ErrBinding) {
			t.Fatalf("unsuitable destination %s: %v", id, err)
		}
	}
	if err := run(io.Discard, "event-backfill-tickets", "recovery", "--limit", "501"); !errors.Is(err, delivery.ErrTicketBackfillLimit) {
		t.Fatalf("invalid limit accepted: %v", err)
	}
	backfill := func(id string, options ...string) (int64, error) {
		args := append([]string{"event-backfill-tickets", id}, options...)
		var output bytes.Buffer
		err := run(&output, args...)
		if err != nil {
			return 0, err
		}
		var result struct{ Queued int64 }
		err = json.Unmarshal(output.Bytes(), &result)
		return result.Queued, err
	}
	wantQueued := func(id string, count int64, options ...string) {
		t.Helper()
		if got, err := backfill(id, options...); err != nil || got != count {
			t.Fatalf("%s queued %d, want %d: %v", id, got, count, err)
		}
	}
	exec(`ALTER TABLE cmp_operation_event_outbox ADD CONSTRAINT fixture_reject_backfill CHECK (sink_id<>'recovery') NOT VALID`)
	if _, err := backfill("recovery"); err == nil {
		t.Fatal("failed backfill storage write returned success")
	}
	exec(`ALTER TABLE cmp_operation_event_outbox DROP CONSTRAINT fixture_reject_backfill`)
	linking, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = linking.Rollback() }()
	if _, err := linking.ExecContext(ctx, `SELECT operation_id FROM cmp_instance_operations WHERE operation_id='locking'
		FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	if _, err := linking.ExecContext(ctx, `INSERT INTO cmp_change_ticket_links (operation_id,tenant_id,project_id,ticket_id)
		VALUES ('locking','tenant','project','CHG-concurrent-link')`); err != nil {
		t.Fatal(err)
	}
	wantQueued("recovery", 1, "--limit", "1")
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			if _, err := backfill("recovery", "--limit", "1"); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	wantQueued("recovery", 0)
	if err := linking.Commit(); err != nil {
		t.Fatal(err)
	}
	wantQueued("recovery", 0)
	wantQueued("secondary", 3)
	wantQueued("secondary", 0)
	var count, copied, originallyDelivered int
	if err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM cmp_operation_event_outbox WHERE sink_id='recovery'),
		(SELECT count(*) FROM cmp_operation_event_outbox AS a JOIN cmp_operation_event_outbox AS b
			ON (a.sequence,a.public_id,a.body)=(b.sequence,b.public_id,b.body) WHERE a.sink_id='recovery' AND b.sink_id='secondary'),
		(SELECT count(*) FROM cmp_operation_event_outbox AS a JOIN cmp_operation_event_outbox AS b
			ON (a.sequence,a.public_id,a.body)=(b.sequence,b.public_id,b.body) WHERE a.sink_id='original' AND b.sink_id='recovery'
			AND a.delivered_at IS NOT NULL)`).Scan(&count, &copied, &originallyDelivered); err != nil || count != 3 || copied != 3 || originallyDelivered != 1 {
		t.Fatalf("backfill did not preserve one delivery identity and body per request: %d %d %d %v", count, copied, originallyDelivered, err)
	}
	dest, err := delivery.NewDestination(configs[1])
	if err != nil {
		t.Fatal(err)
	}
	timeout, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	publisher, err := delivery.NewPublisher(timeout, delivery.NewStore(db), []delivery.Destination{dest}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.Run(timeout) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	expected := map[string]bool{"early": true, "second": true, "reuse": true}
	for range 3 {
		select {
		case id := <-delivered:
			if !expected[id] {
				t.Fatalf("unexpected ticket request %s", id)
			}
			delete(expected, id)
		case <-timeout.Done():
			t.Fatal("backfilled requests were not delivered")
		}
	}
}

func seedTicketBackfill(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT INTO cmp_tenants VALUES ('tenant'),('outside');
		INSERT INTO cmp_projects VALUES ('tenant','project'),('tenant','other'),('outside','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		SELECT tenant_id,name,'service','fixture',name FROM cmp_tenants CROSS JOIN (VALUES ('operator'),('verifier')) AS names(name);
		INSERT INTO cmp_change_ticket_policies (tenant_id,project_id,revision,actions,verifier_id,published_by)
		SELECT tenant_id,project_id,1,ARRAY['start'],'verifier','operator' FROM cmp_projects;
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		SELECT tenant_id,project_id,project_id,'aws-ec2','fixture/ref','aws:'||tenant_id||project_id,'write_enabled' FROM cmp_projects;
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,account_id,'us-east-1','instance',1,now() FROM cmp_cloud_accounts;
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,id,id,'stopped',1 FROM cmp_inventory_scopes CROSS JOIN (VALUES
			('tenant','project','early'),('tenant','project','second'),('tenant','project','reuse'),
			('tenant','project','linked'),('tenant','project','locking'),('tenant','project','expired'),('tenant','project','cancelled'),
			('tenant','project','plain'),('tenant','other','other-project'),('outside','project','other-tenant')) AS v(tenant,account,id)
		WHERE (tenant_id,account_id)=(v.tenant,v.account);
		INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,region,
			action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		SELECT external_id,s.tenant_id,s.account_id,'operator',s.scope_id,external_id,s.account_id,s.region,
			CASE WHEN external_id='plain' THEN 'stop' ELSE 'start' END,'queued',external_id,
			sha256(convert_to(external_id,'UTF8')),1,1,1 FROM cmp_inventory_objects JOIN cmp_inventory_scopes AS s USING (scope_id);
		INSERT INTO cmp_instance_operation_events (operation_id,status)
		SELECT operation_id,status FROM cmp_instance_operations WHERE operation_id<>'reuse';
		INSERT INTO cmp_change_ticket_links (operation_id,tenant_id,project_id,ticket_id)
		VALUES ('linked','tenant','project','CHG-already-linked');
		INSERT INTO cmp_operation_approval_deadlines (operation_id,tenant_id,project_id,expires_at)
		VALUES ('expired','tenant','project',clock_timestamp()-interval '1 minute');
		UPDATE cmp_instance_operations SET status='failed' WHERE operation_id='cancelled'`)
	if err != nil {
		t.Fatal(err)
	}
}
