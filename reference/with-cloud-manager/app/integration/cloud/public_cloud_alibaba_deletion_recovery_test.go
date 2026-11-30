package cloudtest

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func (f *powerFixture) recoverAlibabaDeletion(t *testing.T, db *sql.DB, store operations.Store, app http.Handler,
	scope identity.Scope, actor, reviewer, operation string) {
	t.Helper()
	ctx := t.Context()
	observation := waitFixturePower(t, db, store, scope, actor, operation, "observing", false)
	if observation.OutcomeReason != "submission_outcome_unknown" || observation.ProviderRequestID != "" {
		t.Fatalf("lost Alibaba deletion response: %+v", observation)
	}
	var captured bool
	err := db.QueryRowContext(ctx, `SELECT zone=$2 AND disk_ids=jsonb_build_array('d-root'::text,$3::text)
		FROM cmp_instance_deletion_preservation WHERE operation_id=$1`, operation, f.region+"-a", f.volumeID()).Scan(&captured)
	if err != nil || !captured {
		t.Fatalf("deletion was dispatched without its exact disk set: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET max_attempts=attempts+1 WHERE id=$1`, operation); err != nil {
		t.Fatal(err)
	}
	pending := waitFixturePower(t, db, store, scope, actor, operation, "needs_review", true)
	if !pending.CanRetryDeletionObservation || !pending.RequiresDeletionDiskObservation || f.deletionWrites.Load() != 1 {
		t.Fatalf("original deletion could not be recovered: %+v, writes=%d", pending, f.deletionWrites.Load())
	}
	if _, err := store.Resolve(ctx, reviewer, scope, operation, operations.Resolution{
		Decision: "succeeded", EvidenceRef: "fixture/missing-disk-proof",
	}); !errors.Is(err, operations.ErrConflict) {
		t.Fatalf("manual success bypassed preservation evidence: %v", err)
	}
	var attempt int
	if err := db.QueryRowContext(ctx, `SELECT attempts FROM cmp_operation_tasks WHERE id=$1`, operation).Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	f.deletionDone.Store(true)
	f.deletionDiskMissing.Store(true)
	recovered := resumeFixtureDeletion(t, app, reviewer, operation, "fixture/alibaba-disk-preservation")
	if recovered.ProviderRequestID != "" || recovered.Status != "observing" {
		t.Fatalf("original receipt or status changed during recovery: %+v", recovered)
	}
	waitPreservationRound(t, db, operation, attempt+1, 0)
	f.deletionDiskMissing.Store(false)
	waitPreservationRound(t, db, operation, attempt+2, 1)
	f.deletionDiskMissing.Store(true)
	waitPreservationRound(t, db, operation, attempt+3, 0)
	f.deletionDiskMissing.Store(false)
	pitrExec(t, db, `CREATE SEQUENCE fixture_preservation_conflict;
		CREATE FUNCTION fixture_preservation_retry() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.complete_rounds=2 AND NOT (SELECT is_called FROM fixture_preservation_conflict) THEN
				PERFORM nextval('fixture_preservation_conflict');
				RAISE EXCEPTION 'fixture preservation serialization failure' USING ERRCODE='40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fixture_preservation_retry BEFORE UPDATE OF complete_rounds ON cmp_instance_deletion_preservation
			FOR EACH ROW EXECUTE FUNCTION fixture_preservation_retry();`)
	settled := waitFixturePower(t, db, store, scope, actor, operation, "succeeded", true)
	waitPITRDone(t, db, operation)
	if settled.OutcomeReason != "provider_deletion_confirmed" || settled.ProviderRequestID != "" || f.deletionWrites.Load() != 1 {
		t.Fatalf("Alibaba preservation recovery did not settle exactly once: %+v, writes=%d", settled, f.deletionWrites.Load())
	}
	var notifications int
	var conflictInjected bool
	err = db.QueryRowContext(ctx, `SELECT count(*),(SELECT is_called FROM fixture_preservation_conflict) FROM cmp_operation_event_outbox AS box
		JOIN cmp_instance_operation_events AS e ON e.event_id=box.sequence
		WHERE e.operation_id=$1 AND box.event_type='instance.operation.succeeded'`, operation).Scan(&notifications, &conflictInjected)
	if err != nil || notifications != 1 || !conflictInjected {
		t.Fatalf("confirmed Alibaba deletion emitted %d terminal effects after serialization failure=%t: %v", notifications, conflictInjected, err)
	}
}

func waitPreservationRound(t *testing.T, db *sql.DB, id string, attempt, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		var state, topic string
		var attempts, rounds int
		err := db.QueryRowContext(ctx, `SELECT t.status,t.topic,t.attempts,p.complete_rounds
			FROM cmp_operation_tasks AS t JOIN cmp_instance_deletion_preservation AS p ON p.operation_id=t.id
			WHERE t.id=$1`, id).Scan(&state, &topic, &attempts, &rounds)
		if err != nil {
			t.Fatal(err)
		}
		if topic != "cmp.instance.alibaba-deletion-observation.v1" {
			t.Fatalf("review task could reach an older worker: %q", topic)
		}
		if attempts == attempt && state == "queued" {
			if rounds != want {
				t.Fatalf("preservation observations=%d want=%d", rounds, want)
			}
			return
		}
		if attempts > attempt || state == "done" || state == "dead" {
			t.Fatalf("deletion finalized before every disk was accounted for: %s attempts=%d rounds=%d", state, attempts, rounds)
		}
		if _, err := db.ExecContext(ctx, `UPDATE cmp_operation_tasks SET available_at=clock_timestamp()
			WHERE id=$1 AND status='queued' AND attempts<$2 AND available_at>clock_timestamp()`, id, attempt); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("deletion preservation readback did not finish")
		case <-ticker.C:
		}
	}
}
