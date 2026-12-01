package admissionarchive_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/app/handlers/admissionarchive"
	"with-cloud-manager/internal/dbtest"
	"with-cloud-manager/internal/delivery"
)

func TestAcceptanceAdmissionArchiveReceiver(t *testing.T) {
	ctx := t.Context()
	db := dbtest.Open(t)
	archive := delivery.NewAdmissionArchive(db)
	binding := delivery.ArchiveBinding{Source: "primary", Sink: "main-sink", Tenant: "tenant", Project: "project",
		Secret: "test-admission-archive-db-signing-secret"}
	other := binding
	other.Source, other.Sink = "other", "other-sink"
	other.Secret = "test-independent-source-op-signing-secret"
	if _, err := admissionarchive.New(archive, []delivery.ArchiveBinding{binding, binding}); !errors.Is(err, delivery.ErrBinding) {
		t.Fatalf("duplicate receiving sink accepted: %v", err)
	}
	handler, err := admissionarchive.New(archive, []delivery.ArchiveBinding{binding, other})
	if err != nil {
		t.Fatal(err)
	}
	probe := func(path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		if w.Code != want {
			t.Fatalf("%s returned %d, want %d", path, w.Code, want)
		}
	}
	probe("/healthz", http.StatusNoContent)
	probe("/readyz", http.StatusServiceUnavailable)
	for range 2 {
		if err := archive.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	probe("/readyz", http.StatusNoContent)
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `SET synchronous_commit=off;
		CREATE FUNCTION assert_archive_sync() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF current_setting('synchronous_commit')='off' THEN
				RAISE EXCEPTION 'archive write attempted asynchronous commit';
			END IF;
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER fixture_admission_sync BEFORE INSERT ON cmp_archived_admissions
			FOR EACH ROW EXECUTE FUNCTION assert_archive_sync();
		CREATE TRIGGER fixture_confirmation_sync BEFORE INSERT OR UPDATE ON cmp_archived_admission_confirmations
			FOR EACH ROW EXECUTE FUNCTION assert_archive_sync();`); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, time.November, 5, 1, 2, 3, 456000, time.UTC)
	event := delivery.AdmissionEvent{DeliveryID: "00000000-0000-4000-8000-000000000001", Sequence: "1", SchemaVersion: 1,
		Type: delivery.AdmissionTopic, OccurredAt: at, AcceptedAt: at, Tenant: binding.Tenant, Project: binding.Project,
		OperationID: "operation-1", AdmissionID: "cmp-op-admission-v1:operation-1", Account: "account", Region: "ap-guangzhou",
		ResourceKind: "instance", Action: "start", Status: "awaiting_approval"}
	encode := func(value delivery.AdmissionEvent) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	deliver := func(dst delivery.ArchiveBinding, event delivery.AdmissionEvent, body []byte, age time.Duration, alter func(*http.Request), want int) {
		t.Helper()
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/events", bytes.NewReader(body))
		timestamp := strconv.FormatInt(time.Now().Add(-age).Unix(), 10)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Webhook-Id", dst.Sink)
		request.Header.Set("X-Webhook-Delivery", event.DeliveryID)
		request.Header.Set("X-Webhook-Event", event.Type)
		request.Header.Set("X-Webhook-Timestamp", timestamp)
		request.Header.Set("X-Webhook-Signature", "v1="+webhook.SignV1(dst.Secret, timestamp, body))
		if alter != nil {
			alter(request)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, request)
		if w.Code != want {
			t.Fatalf("webhook returned %d, want %d: %s", w.Code, want, w.Body.String())
		}
	}
	raw := encode(event)
	deliver(binding, event, raw, 0, nil, http.StatusNoContent)
	var received, confirmed time.Time
	if err := db.QueryRowContext(ctx, `SELECT a.received_at,c.confirmed_at
		FROM cmp_archived_admissions a JOIN cmp_archived_admission_confirmations c USING (source_id,operation_id)
		WHERE source_id=$1`, binding.Source).Scan(&received, &confirmed); err != nil {
		t.Fatal(err)
	}
	deliver(binding, event, raw, 0, nil, http.StatusNoContent)
	otherEvent := event
	otherEvent.Action = "stop"
	deliver(other, otherEvent, encode(otherEvent), 0, nil, http.StatusNoContent)
	deliver(binding, event, raw, 6*time.Minute, nil, http.StatusUnauthorized)
	deliver(binding, event, raw, 0, func(r *http.Request) {
		r.Header.Set("X-Webhook-Signature", "v1=bad")
	}, http.StatusUnauthorized)
	deliver(binding, event, raw, 0, func(r *http.Request) {
		r.Header.Add("X-Webhook-Id", other.Sink)
	}, http.StatusUnauthorized)
	deliver(binding, event, raw, 0, func(r *http.Request) {
		r.Header.Set("X-Webhook-Delivery", event.DeliveryID[:len(event.DeliveryID)-1]+"2")
	}, http.StatusBadRequest)
	deliver(binding, event, append([]byte(`{"status":"queued",`), raw[1:]...), 0, nil, http.StatusBadRequest)
	deliver(binding, event, bytes.Repeat([]byte("x"), delivery.AdmissionBodyLimit+1), 0, nil, http.StatusRequestEntityTooLarge)
	changed := event
	changed.Project = "foreign"
	deliver(binding, changed, encode(changed), 0, nil, http.StatusBadRequest)
	changed = event
	changed.Status = "queued"
	deliver(binding, changed, encode(changed), 0, nil, http.StatusConflict)
	changed = event
	changed.OperationID, changed.AdmissionID = "operation-2", "cmp-op-admission-v1:operation-2"
	deliver(binding, changed, encode(changed), 0, nil, http.StatusConflict)
	changed = event
	changed.Type = "instance.operation.succeeded"
	deliver(binding, changed, encode(changed), 0, nil, http.StatusNoContent)
	changed = event
	changed.SchemaVersion = 2
	deliver(binding, changed, encode(changed), 0, nil, http.StatusBadRequest)
	asset, emptyVolume := "fixture-instance", ""
	changed.Action, changed.AssetID, changed.VolumeID = "attach-volume", &asset, &emptyVolume
	deliver(binding, changed, encode(changed), 0, nil, http.StatusBadRequest)
	changed.SchemaVersion, changed.Action = 1, "start"
	deliver(binding, changed, encode(changed), 0, nil, http.StatusBadRequest)

	exported, err := archive.Export(ctx, binding.Source, at, at)
	digest := sha256.Sum256(raw)
	if err != nil || len(exported.Receipts) != 1 || exported.Receipts[0].OperationID != event.OperationID ||
		exported.Receipts[0].BodySHA256 != hex.EncodeToString(digest[:]) || !exported.Receipts[0].AcceptedAt.Equal(at) ||
		received.IsZero() || !exported.Receipts[0].ReceivedAt.Equal(received) || exported.Receipts[0].ConfirmedAt == nil ||
		!exported.Receipts[0].ConfirmedAt.Equal(confirmed) || confirmed.Before(received) {
		t.Fatalf("unexpected export at accepted boundary: %+v, %v", exported, err)
	}
	empty, err := archive.Export(ctx, binding.Source, at.Add(time.Microsecond), at.Add(time.Second))
	if err != nil || empty.Receipts == nil || len(empty.Receipts) != 0 {
		t.Fatalf("window included an earlier admission: %+v, %v", empty, err)
	}
	otherExport, err := archive.Export(ctx, other.Source, at, at)
	if err != nil || len(otherExport.Receipts) != 1 || otherExport.Receipts[0].Action != otherEvent.Action {
		t.Fatalf("source namespace was not isolated: %+v, %v", otherExport, err)
	}
	if _, err := archive.Export(ctx, binding.Source, at, at.Add(time.Nanosecond)); !errors.Is(err, delivery.ErrArchiveWindow) {
		t.Fatalf("sub-microsecond bound accepted: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE cmp_archived_admissions SET body='{}'::bytea WHERE source_id=$1", binding.Source); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.Export(ctx, binding.Source, at, at); !errors.Is(err, delivery.ErrArchiveConflict) {
		t.Fatalf("corrupt export accepted: %v", err)
	}
	delayed := event
	delayed.DeliveryID, delayed.OperationID, delayed.AdmissionID = "00000000-0000-4000-8000-000000000009", "delayed", "cmp-op-admission-v1:delayed"
	delayed.AcceptedAt, delayed.OccurredAt = at.Add(2*time.Second), at.Add(2*time.Second)
	if _, err := db.ExecContext(ctx, `ALTER TABLE cmp_archived_admission_confirmations
		ADD CONSTRAINT fixture_confirmation_unavailable CHECK (confirmed_at IS NULL) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	deliver(binding, delayed, encode(delayed), 0, nil, http.StatusServiceUnavailable)
	pending, err := archive.Lookup(ctx, binding.Source, []string{delayed.OperationID})
	if err != nil || len(pending) != 1 || pending[0].ConfirmedAt != nil {
		t.Fatalf("receipt was not retained without a durability confirmation: %+v %v", pending, err)
	}
	var cutoff time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE cmp_archived_admission_confirmations DROP CONSTRAINT fixture_confirmation_unavailable"); err != nil {
		t.Fatal(err)
	}
	deliver(binding, delayed, encode(delayed), 0, nil, http.StatusNoContent)
	retried, err := archive.Lookup(ctx, binding.Source, []string{delayed.OperationID})
	if err != nil || len(retried) != 1 || retried[0].ConfirmedAt == nil || !retried[0].ConfirmedAt.After(cutoff) ||
		!retried[0].ReceivedAt.Equal(pending[0].ReceivedAt) {
		t.Fatalf("retry did not supply a fresh confirmation while preserving the body timestamp: %+v %v", retried, err)
	}
	var synchronous string
	if err := db.QueryRowContext(ctx, "SHOW synchronous_commit").Scan(&synchronous); err != nil || synchronous != "off" {
		t.Fatalf("synchronous commit override escaped the transaction: %s %v", synchronous, err)
	}
	if _, err := db.ExecContext(ctx, "DROP TABLE cmp_archived_admissions CASCADE"); err != nil {
		t.Fatal(err)
	}
	probe("/readyz", http.StatusServiceUnavailable)
	deliver(binding, event, raw, 0, nil, http.StatusServiceUnavailable)
}
