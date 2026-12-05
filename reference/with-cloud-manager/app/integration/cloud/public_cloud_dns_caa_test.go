package cloudtest

import (
	"database/sql"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
)

func TestAcceptancePublicCloudDNSCAA(t *testing.T) {
	for _, f := range dnsCreationFixtures() {
		f.caa = true
		t.Run(f.command+"/create", func(t *testing.T) {
			t.Parallel()
			testPublicCloudDNSCreation(t, f)
		})
	}
	for _, scenario := range []struct {
		name string
		run  func(*testing.T, *dnsStatusFixture)
	}{
		{"status", testPublicCloudDNSStatus},
		{"update", func(t *testing.T, f *dnsStatusFixture) {
			testPublicCloudDNSUpdate(t, &dnsUpdateFixture{dnsStatusFixture: f})
		}},
		{"delete", func(t *testing.T, f *dnsStatusFixture) {
			testPublicCloudDNSDeletion(t, &dnsDeletionFixture{dnsStatusFixture: f})
		}},
	} {
		for _, f := range dnsStatusFixtures() {
			f.caa = true
			t.Run(f.command+"/"+scenario.name, func(t *testing.T) {
				t.Parallel()
				scenario.run(t, f)
			})
		}
	}
}

func assertDNSCAACancelQueued(t *testing.T, db *sql.DB, store operations.Store, scope identity.Scope, actor, reviewer string, op operations.Operation) {
	t.Helper()
	ctx := t.Context()
	if _, err := store.Approve(ctx, reviewer, scope, op.ID, operations.Approval{Decision: "approve"}); err != nil {
		t.Fatal(err)
	}
	assertDNSRecordTaskTopic(t, db, op.ID, "CAA")
	var state string
	if err := db.QueryRowContext(ctx, `SELECT state FROM cmp_operation_queue_snapshot WHERE operation_id=$1`, op.ID).Scan(&state); err != nil || state != "ready" {
		t.Fatalf("expected CAA task on the ready queue: state=%s err=%v", state, err)
	}
	if canceled, err := store.CancelBeforeDispatch(ctx, actor, scope, op.ID); err != nil || canceled.OutcomeReason != "canceled_before_dispatch" {
		t.Fatalf("cancel queued CAA task: %+v %v", canceled, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT status FROM cmp_operation_tasks WHERE id=$1`, op.ID).Scan(&state); err != nil || state != "done" {
		t.Fatalf("expected canceled CAA task to leave the queue: state=%s err=%v", state, err)
	}
}

func assertDNSCAAFirstLease(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	var leased bool
	if err := db.QueryRowContext(t.Context(), `SELECT first_lease_at IS NOT NULL FROM cmp_operation_tasks WHERE id=$1`, id).Scan(&leased); err != nil || !leased {
		t.Fatalf("first CAA lease was not recorded: %v", err)
	}
}
