package controller

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceScheduleSettlementRejectsReplacedCredential(t *testing.T) {
	for _, test := range []struct {
		name     string
		cause    error
		shutdown bool
	}{
		{name: "successful publication"},
		{name: "throttle", cause: &provider.Failure{Kind: provider.Throttled, RetryAfter: time.Hour}},
		{name: "budget deferral", cause: &provider.InventoryReadDeferred{RetryAt: time.Now().Add(time.Hour)}},
		{name: "shutdown with throttle", shutdown: true, cause: &provider.Failure{Kind: provider.Throttled, RetryAfter: time.Hour}},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, store := prepareAccountDispatch(t, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var dispatched Task
			var published bool
			worked, err := store.step(ctx, func(_ context.Context, task Task) (Publish, error) {
				dispatched = task
				dispatchExec(t, db, `UPDATE cmp_cloud_accounts SET credential_ref='fixture/replacement'
					WHERE (tenant_id,account_id)=($1,$2)`, task.Key.Tenant, task.Key.Account)
				if test.shutdown {
					cancel()
				}
				return func(context.Context, *sql.Tx) error {
					published = true
					return nil
				}, test.cause
			}, inventoryPool)
			if !worked || err != nil || published || dispatched.CredentialRevision != 1 {
				t.Fatalf("old credential completed an attempt: worked=%t published=%t credential=%d error=%v",
					worked, published, dispatched.CredentialRevision, err)
			}
			var untouched, accountReady bool
			if err := db.QueryRowContext(t.Context(), `SELECT
					s.last_outcome IS NULL AND s.last_finished_at IS NULL AND s.failures=0
					AND s.lease_until IS NULL AND s.next_at<=clock_timestamp(),
					d.lease_until IS NULL AND d.cooldown_until IS NULL
				FROM cmp_inventory_schedules s JOIN cmp_inventory_account_dispatch d USING (tenant_id,account_id)
				WHERE s.schedule_id=$1`, dispatched.Lease.ID).Scan(&untouched, &accountReady); err != nil || !untouched || !accountReady {
				t.Fatalf("stale settlement affected the replacement: schedule ready=%t account ready=%t error=%v", untouched, accountReady, err)
			}
			replacement := claimAccountFixture(t, store)
			if replacement.id != dispatched.Lease.ID || replacement.task.CredentialRevision != 2 || replacement.fence <= dispatched.Lease.Fence {
				t.Fatalf("replacement credential did not immediately reclaim the same schedule: %+v", replacement.task)
			}
			if err := store.finish(t.Context(), replacement, nextAttempt(replacement, nil), nil); err != nil {
				t.Fatalf("replacement credential could not settle the schedule: %v", err)
			}
		})
	}
}
