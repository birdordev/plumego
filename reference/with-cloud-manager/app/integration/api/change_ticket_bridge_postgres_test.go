package apitest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/app"
	bridgehttp "with-cloud-manager/app/handlers/ticketbridge"
	"with-cloud-manager/app/routers"
	"with-cloud-manager/app/services/ticketbridge"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptanceChangeTicketBridge(t *testing.T) {
	db, ctx := dbtest.Open(t), t.Context()
	if err := app.MigrateCloudManager(ctx, db); err != nil {
		t.Fatal(err)
	}
	seedTicketBackfill(t, db)
	const platformToken = "fixture-ticket-bridge-verifier-token"
	digest := sha256.Sum256([]byte(platformToken))
	cmdbExec(t, db, `INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role)
		VALUES ('tenant','project','verifier','viewer')`)
	cmdbExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','verifier',clock_timestamp()+interval '10 minutes')`, digest[:])
	api, err := routers.NewAPI(db, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	platform := httptest.NewTLSServer(api)
	defer platform.Close()
	fixture := &bridgeITSMFixture{}
	itsm := httptest.NewTLSServer(http.HandlerFunc(fixture.serve))
	defer itsm.Close()
	scope := ticketbridge.Scope{Tenant: "tenant", Project: "project"}
	service, err := ticketbridge.New(ticketbridge.Config{Scope: scope, PlatformURL: platform.URL, PlatformToken: platformToken,
		ITSMURL: itsm.URL + "/adapter", ITSMToken: bridgeITSMToken}, platform.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	signing := bridgehttp.SigningConfig{SinkID: "bridge", RequestSecret: "fixture-change-request-signing-secret",
		DecisionSecret: "fixture-change-decision-signing-secret"}
	handler, err := bridgehttp.New(service, signing)
	if err != nil {
		t.Fatal(err)
	}
	id := ticketbridge.Identity{Scope: scope, OperationID: "early"}
	event := ticketbridge.Event{ID: "00000000-0000-4000-8000-000000000001", Sequence: 1, Type: ticketbridge.RequestTopic,
		SchemaVersion: 1, OccurredAt: time.Now().UTC(),
		Request: ticketbridge.Request{Identity: id, PolicyRevision: 1, Account: "project", Region: "us-east-1",
			Action: "start", ResourceKind: "instance", AssetID: "early"}}
	eventRequest := func(event ticketbridge.Event, stamp time.Time) *http.Request {
		t.Helper()
		r := signedBridgeRequest(t, "/events", signing.RequestSecret, stamp, event)
		r.Header.Set("X-Webhook-Id", signing.SinkID)
		r.Header.Set("X-Webhook-Event", ticketbridge.RequestTopic)
		r.Header.Set("X-Webhook-Delivery", event.ID)
		return r
	}
	send := func(r *http.Request, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s status %d, want %d: %s", r.URL.Path, w.Code, want, w.Body.String())
		}
	}
	send(eventRequest(event, event.OccurredAt.Add(-6*time.Minute)), http.StatusUnauthorized)
	duplicate := eventRequest(event, time.Now())
	duplicate.Header.Add("X-Webhook-Signature", duplicate.Header.Get("X-Webhook-Signature"))
	send(duplicate, http.StatusUnauthorized)
	foreign := event
	foreign.Project = "other"
	send(eventRequest(foreign, time.Now()), http.StatusBadRequest)
	stale := event
	stale.PolicyRevision++
	send(eventRequest(stale, time.Now()), http.StatusConflict)
	terminal := signedBridgeRequest(t, "/events", signing.RequestSecret, time.Now(), map[string]string{
		"id": event.ID, "tenant": scope.Tenant, "project": scope.Project, "type": "instance.operation.succeeded", "operation_id": "unrelated",
	})
	terminal.Header.Set("X-Webhook-Id", signing.SinkID)
	terminal.Header.Set("X-Webhook-Event", "instance.operation.succeeded")
	terminal.Header.Set("X-Webhook-Delivery", event.ID)
	send(terminal, http.StatusNoContent)
	if got := fixture.count(); got != 0 {
		t.Fatalf("unverified events opened %d tickets", got)
	}

	deliverBridgeTicket(t, db, handler, signing, scope)
	if got := fixture.count(); got != 1 {
		t.Fatalf("outbox retry created %d tickets", got)
	}
	// A restored or reconfigured sender may give the same operation a new delivery identity.
	event.ID = "00000000-0000-4000-8000-000000000002"
	event.Sequence++
	send(eventRequest(event, time.Now()), http.StatusNoContent)
	if got := fixture.count(); got != 1 {
		t.Fatalf("lost ticket acknowledgement or changed delivery created %d tickets", got)
	}

	notice := ticketbridge.DecisionNotice{Identity: id, TicketID: "CHG-bridge"}
	decision := func(secret string, notice ticketbridge.DecisionNotice, want int) {
		t.Helper()
		send(signedBridgeRequest(t, "/decisions", secret, time.Now(), notice), want)
	}
	decision(signing.RequestSecret, notice, http.StatusUnauthorized)
	invalid := notice
	invalid.TicketID = "CHG-other"
	decision(signing.DecisionSecret, invalid, http.StatusConflict)
	decision(signing.DecisionSecret, notice, http.StatusNoContent)
	read := func() operations.ChangeTicket {
		t.Helper()
		ticket, err := operations.NewStore(db).GetChangeTicket(ctx, platformToken,
			identity.Scope{Tenant: scope.Tenant, Project: scope.Project}, id.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	if read().Evidence != nil {
		t.Fatal("pending ITSM ticket was treated as approval")
	}
	expires := time.Now().UTC().Add(time.Hour)
	approval := operations.TicketEvidenceInput{TicketID: notice.TicketID, SourceRevision: 5, Decision: "approved", ValidUntil: &expires}
	fixture.set(approval)
	decision(signing.DecisionSecret, notice, http.StatusNoContent)
	now := read()
	if !now.Ready || now.Evidence == nil || now.Evidence.SourceRevision != 5 {
		t.Fatalf("the actual upstream approval did not reach the platform: %+v", now)
	}
	decision(signing.DecisionSecret, notice, http.StatusNoContent)
	withdrawal := operations.TicketEvidenceInput{TicketID: notice.TicketID, SourceRevision: 6, Decision: "revoked"}
	fixture.set(withdrawal)
	decision(signing.DecisionSecret, notice, http.StatusNoContent)
	fixture.set(approval)
	decision(signing.DecisionSecret, notice, http.StatusNoContent)
	now = read()
	if now.Ready || now.Evidence == nil || now.Evidence.SourceRevision != 6 {
		t.Fatalf("stale external read resurrected a withdrawn approval: %+v", now)
	}
	var receipts int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM cmp_change_ticket_receipts WHERE operation_id='early'`).Scan(&receipts); err != nil || receipts != 2 {
		t.Fatalf("duplicate notice created an extra receipt: count=%d err=%v", receipts, err)
	}
}

func deliverBridgeTicket(t *testing.T, db *sql.DB, handler http.Handler, signing bridgehttp.SigningConfig, scope ticketbridge.Scope) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	receiver := httptest.NewTLSServer(handler)
	defer receiver.Close()
	// Hand a single pending application to the delivery worker; the remaining fixtures stay in a state that must not be backfilled.
	cmdbExec(t, db, `UPDATE cmp_instance_operations SET status='failed' WHERE operation_id IN ('second','locking')`)
	store := delivery.NewStore(db)
	dest, err := delivery.NewDestination(delivery.Config{ID: signing.SinkID, Tenant: scope.Tenant, Project: scope.Project,
		Endpoint: receiver.URL + "/events", Secret: signing.RequestSecret, IncludeChangeTickets: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Register(ctx, dest); err != nil {
		t.Fatal(err)
	}
	if count, err := store.BackfillChangeTickets(ctx, dest, 10); err != nil || count != 1 {
		t.Fatalf("queue bridge request: count=%d err=%v", count, err)
	}
	publisher, err := delivery.NewPublisher(ctx, store, []delivery.Destination{dest}, receiver.Client())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- publisher.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var attempts int
		var delivered, failed bool
		err := db.QueryRowContext(ctx, `SELECT attempts,delivered_at IS NOT NULL,failed_at IS NOT NULL
			FROM cmp_operation_event_outbox WHERE sink_id=$1 AND event_type='change.ticket.requested'`,
			signing.SinkID).Scan(&attempts, &delivered, &failed)
		if err != nil || failed {
			t.Fatalf("outbox did not deliver ticket request: attempts=%d failed=%v err=%v", attempts, failed, err)
		}
		if delivered {
			if attempts != 2 {
				t.Fatalf("lost upstream reply required one retry, got %d attempts", attempts)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("outbox did not settle the retry")
		case <-ticker.C:
		}
	}
}

func signedBridgeRequest(t *testing.T, path, secret string, stamp time.Time, body any) *http.Request {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
	timestamp := strconv.FormatInt(stamp.Unix(), 10)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Webhook-Timestamp", timestamp)
	r.Header.Set("X-Webhook-Signature", "v1="+webhook.SignV1(secret, timestamp, payload))
	return r
}

const bridgeITSMToken = "fixture-bridge-itsm-token"

type bridgeITSMFixture struct {
	mu       sync.Mutex
	created  int
	request  ticketbridge.Request
	evidence operations.TicketEvidenceInput
}

func (f *bridgeITSMFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+bridgeITSMToken || r.URL.Path != "/adapter/tenants/tenant/projects/project/change-tickets/early" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPut {
		var request ticketbridge.Request
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if f.created == 0 {
			f.created++
			f.request = request
			f.evidence = operations.TicketEvidenceInput{TicketID: "CHG-bridge", Decision: "pending"}
			if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
				_ = conn.Close()
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if f.request != request {
			w.WriteHeader(http.StatusConflict)
			return
		}
	} else if r.Method != http.MethodGet || f.created == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": ticketbridge.Ticket{Identity: f.request.Identity,
		PolicyRevision: f.request.PolicyRevision, TicketEvidenceInput: f.evidence}})
}

func (f *bridgeITSMFixture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.created
}

func (f *bridgeITSMFixture) set(evidence operations.TicketEvidenceInput) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.evidence = evidence
}
