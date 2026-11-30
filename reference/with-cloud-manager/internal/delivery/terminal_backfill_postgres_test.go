package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"
)

func TestAcceptanceTerminalBackfill(t *testing.T) {
	ctx := t.Context()
	db := openDeliveryTestDB(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO cmp_tenants VALUES ('tenant'),('foreign');
		INSERT INTO cmp_projects VALUES ('tenant','project'),('tenant','elsewhere'),('foreign','project');
		INSERT INTO cmp_principals (tenant_id,principal_id,kind,issuer,subject)
		SELECT tenant_id,'operator','service','fixture','operator' FROM cmp_tenants;
		INSERT INTO cmp_cloud_accounts (tenant_id,account_id,project_id,provider,credential_ref,remote_identity,mode)
		SELECT tenant_id,'account','project','aws-ec2','fixture/reader',tenant_id || ':fixture','write_enabled' FROM cmp_tenants;
		INSERT INTO cmp_inventory_scopes (tenant_id,account_id,region,kind,credential_revision,lease_until)
		SELECT tenant_id,'account','us-east-1','instance',1,statement_timestamp() FROM cmp_tenants;
		INSERT INTO cmp_inventory_objects (scope_id,external_id,name,status,seen_generation)
		SELECT scope_id,'vm','vm','stopped',1 FROM cmp_inventory_scopes;`)
	record := func(id, tenant, project, status string, at time.Time) {
		t.Helper()
		exec(`INSERT INTO cmp_instance_operations (operation_id,tenant_id,project_id,principal_id,scope_id,external_id,account_id,
			region,action,status,idempotency_key,request_hash,credential_revision,membership_revision,ownership_revision)
		SELECT $1,tenant_id,$2,'operator',scope_id,'vm',account_id,region,'start',$3,$1,decode(repeat('00',32),'hex'),1,1,1
		FROM cmp_inventory_scopes WHERE tenant_id=$4`, id, project, status, tenant)
		exec(`INSERT INTO cmp_instance_operation_events (operation_id,status,recorded_at) VALUES ($1,$2,$3)`, id, status, at)
	}
	const key = "fixture-terminal-backfill-signing-secret"
	confirmed := make(chan TerminalReceipt, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checked, err := webhook.VerifyHMAC(r, webhook.HMACConfig{Secret: []byte(key), Header: "X-Webhook-Signature", Prefix: "v1=",
			SignedFormat: webhook.PayloadTimestampBody, Replay: webhook.HMACReplayConfig{TimestampHeader: "X-Webhook-Timestamp"}})
		if err != nil || r.Header.Get("X-Webhook-Id") != "late" {
			t.Errorf("event verification failed: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var event struct {
			ID, Tenant, Project string
			TerminalReceipt
		}
		if err := json.Unmarshal(checked.Body, &event); err != nil || event.Tenant != "tenant" || event.Project != "project" ||
			event.ID != r.Header.Get("X-Webhook-Delivery") || event.Type != r.Header.Get("X-Webhook-Event") ||
			event.EffectID != "cmp-op-final-v1:"+event.OperationID {
			t.Errorf("unexpected signed delivery: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		digest := sha256.Sum256(checked.Body)
		event.DeliveryID, event.BodySHA256 = event.ID, hex.EncodeToString(digest[:])
		confirmed <- event.TerminalReceipt
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	store := NewStore(db)
	destination := func(id, path string) Destination {
		t.Helper()
		d, err := NewDestination(Config{ID: id, Tenant: "tenant", Project: "project", Endpoint: server.URL + path, Secret: key})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	register := func(d Destination) {
		t.Helper()
		if err := store.Register(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	disable := func(d Destination) {
		t.Helper()
		if err := store.Disable(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	primary, late, peer := destination("primary", "/primary"), destination("late", "/late"), destination("peer", "/peer")
	register(primary)
	from := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	window := ReceiptCoverage{From: from, Until: from.Add(time.Minute)}
	record("copied", "tenant", "project", "succeeded", from)
	disable(primary)
	record("generated", "tenant", "project", "failed", from.Add(time.Second))
	record("before", "tenant", "project", "succeeded", from.Add(-time.Microsecond))
	record("until", "tenant", "project", "succeeded", window.Until)
	record("needs-review", "tenant", "project", "needs_review", from)
	record("other-project", "tenant", "elsewhere", "succeeded", from)
	record("other-tenant", "foreign", "project", "succeeded", from)
	register(late)
	register(peer)
	manifest := ReceiptManifest{Sink: late.id, Tenant: late.tenant, Project: late.project, Coverage: &window, Receipts: []TerminalReceipt{}}
	missing, err := store.ReconcileTerminalReceipts(ctx, late, manifest)
	if err != nil || missing.Clean || len(missing.Items) != 2 || missing.Items[0].OperationID != "copied" ||
		missing.Items[0].SourceDeliveryState != "not_enqueued" || missing.Items[1].SourceDeliveryState != "not_enqueued" {
		t.Fatalf("missing deliveries = %+v, error = %v", missing, err)
	}
	for _, denied := range []Destination{primary, destination(late.id, "/wrong-endpoint")} {
		if queued, err := store.BackfillTerminalEvents(ctx, denied, window, 1); queued != 0 || !errors.Is(err, ErrBinding) {
			t.Fatalf("unavailable binding admitted: queued = %d, error = %v", queued, err)
		}
	}
	backfill := func(dest Destination, limit int, want int64) {
		t.Helper()
		if count, err := store.BackfillTerminalEvents(ctx, dest, window, limit); err != nil || count != want {
			t.Fatalf("backfill %s queued = %d, want %d, error = %v", dest.id, count, want, err)
		}
	}
	backfill(late, 1, 1)
	concurrent := make(chan error, 2)
	for _, d := range []Destination{late, peer} {
		go func() { _, err := store.BackfillTerminalEvents(ctx, d, window, 2); concurrent <- err }()
	}
	for range 2 {
		if err := <-concurrent; err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []Destination{late, peer} {
		if _, err := store.BackfillTerminalEvents(ctx, d, window, 2); err != nil {
			t.Fatal(err)
		}
		backfill(d, 2, 0)
	}
	var count, copies int
	if err := db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE EXISTS (
		SELECT 1 FROM cmp_operation_event_outbox AS original WHERE original.sequence=box.sequence
		AND original.sink_id IN ('primary','peer') AND (original.public_id,original.body)=(box.public_id,box.body)))
		FROM cmp_operation_event_outbox AS box WHERE box.sink_id='late'`).Scan(&count, &copies); err != nil || count != 2 || copies != 2 {
		t.Fatalf("backfilled rows = %d, byte-identical copies = %d, error = %v", count, copies, err)
	}
	publisher, err := NewPublisher(ctx, store, []Destination{late}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	disable(late)
	if worked, err := publisher.step(ctx, PublisherBackfill); err != nil || worked {
		t.Fatalf("disabled sink processed backlog: worked = %t, error = %v", worked, err)
	}
	register(late)
	for range 2 {
		if worked, err := publisher.step(ctx, PublisherBackfill); err != nil || !worked {
			t.Fatalf("publisher did not deliver: worked = %t, error = %v", worked, err)
		}
	}
	close(confirmed)
	for receipt := range confirmed {
		manifest.Receipts = append(manifest.Receipts, receipt)
	}
	reconciled, err := store.ReconcileTerminalReceipts(ctx, late, manifest)
	if err != nil || !reconciled.Clean || reconciled.Counts["matched"] != 2 {
		t.Fatalf("reconciled deliveries = %+v, error = %v", reconciled, err)
	}
	backfill(late, 2, 0)
}
