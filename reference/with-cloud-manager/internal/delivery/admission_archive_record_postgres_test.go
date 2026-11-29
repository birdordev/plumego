package delivery

import (
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"with-cloud-manager/internal/dbschema"
	"with-cloud-manager/internal/dbtest"
)

func TestAcceptanceAdmissionArchiveConfirmsLegacyReceiptOnRetry(t *testing.T) {
	ctx, db := t.Context(), dbtest.Open(t)
	if err := dbschema.Apply(ctx, db, admissionReceiverMigration); err != nil {
		t.Fatal(err)
	}
	binding := ArchiveBinding{Source: "legacy", Sink: "archive", Tenant: "tenant", Project: "project",
		Secret: "fixture-legacy-admission-signing-secret"}
	at := time.Date(2026, time.November, 28, 1, 0, 0, 0, time.UTC)
	event := AdmissionEvent{DeliveryID: "00000000-0000-4000-8000-000000000001", Sequence: "1", SchemaVersion: 1,
		Type: AdmissionTopic, OccurredAt: at, AcceptedAt: at, OperationID: "legacy-operation",
		AdmissionID: "cmp-op-admission-v1:legacy-operation", Tenant: binding.Tenant, Project: binding.Project,
		Account: "account", ResourceKind: "instance", Action: "start", Status: "queued"}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL synchronous_commit=off"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cmp_archived_admissions
		(source_id,operation_id,delivery_id,accepted_at,received_at,body_hash,body)
		VALUES ($1,$2,$3,$4,$4,$5,$6)`, binding.Source, event.OperationID, event.DeliveryID, at, digest[:], raw); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := dbschema.Apply(ctx, db, admissionConfirmationMigration); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_archived_admissions
		(source_id,operation_id,delivery_id,accepted_at,received_at,body_hash,body)
		SELECT 'legacy-confirmed',operation_id,delivery_id,accepted_at,received_at,body_hash,body
		FROM cmp_archived_admissions WHERE source_id=$1 AND operation_id=$2`, binding.Source, event.OperationID); err != nil {
		t.Fatal(err)
	}
	oldConfirmation := at.Add(time.Millisecond)
	if _, err := db.ExecContext(ctx, `INSERT INTO cmp_archived_admission_confirmations
		(source_id,operation_id,confirmed_at) VALUES ('legacy-confirmed',$1,$2)`, event.OperationID, oldConfirmation); err != nil {
		t.Fatal(err)
	}
	archive := NewAdmissionArchive(db)
	if err := archive.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	history, err := archive.Export(ctx, "legacy-confirmed", at, at)
	if err != nil || len(history.Receipts) != 1 || history.Receipts[0].ConfirmedAt == nil ||
		!history.Receipts[0].ConfirmedAt.Equal(oldConfirmation) || history.Receipts[0].StandbyVerifiedAt != nil {
		t.Fatalf("migration changed the historical confirmation or invented standby verification: %+v, %v", history, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_archived_admission_confirmations SET standby_verified_at=$2
		WHERE source_id='legacy-confirmed' AND operation_id=$1`, event.OperationID, at); err == nil {
		t.Fatal("archive accepted standby verification before the confirmation")
	}
	initial, err := archive.Lookup(ctx, binding.Source, []string{event.OperationID})
	if err != nil || len(initial) != 1 || initial[0].ConfirmedAt != nil {
		t.Fatalf("legacy migration invented historical confirmation: %+v, %v", initial, err)
	}
	var cutoff time.Time
	if err := db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&cutoff); err != nil {
		t.Fatal(err)
	}
	if err := archive.Record(ctx, binding, event, raw); err != nil {
		t.Fatal(err)
	}
	out, err := archive.Export(ctx, binding.Source, at, at)
	if err != nil || len(out.Receipts) != 1 || out.Receipts[0].ConfirmedAt == nil || out.Receipts[0].StandbyVerifiedAt != nil ||
		!out.Receipts[0].ConfirmedAt.After(cutoff) || !out.Receipts[0].ReceivedAt.Equal(at) ||
		out.Receipts[0].BodySHA256 != initial[0].BodySHA256 {
		t.Fatalf("legacy retry did not preserve evidence while confirming it now: %+v, %v", out, err)
	}
}
