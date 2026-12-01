package controller

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/provider"
)

func TestAcceptanceIdleReadCooldown(t *testing.T) {
	db, store := prepareAccountDispatch(t, 4)
	ctx := t.Context()
	dispatchExec(t, db, `INSERT INTO cmp_inventory_schedules(tenant_id,account_id,region,kind,target_id,interval_seconds,next_at)
		VALUES ('tenant','account-01','region-1','instance-idle','instance',3600,statement_timestamp()-interval '4 seconds'),
		       ('tenant','account-01','region-2','instance-idle','instance',3600,statement_timestamp()-interval '3 seconds'),
		       ('tenant','account-04','region-1','instance-idle','instance',3600,statement_timestamp()-interval '2 seconds'),
		       ('tenant','account-02','region-1','instance-idle','instance',3600,statement_timestamp()-interval '1 second')`)
	claim := func(account string) job {
		t.Helper()
		j, err := NewStore(db).claimIdleAnalysis(ctx, 2*time.Minute)
		if err != nil || j.task.Key.Account != account {
			t.Fatalf("claim selected %q, want %q (%v)", j.task.Key.Account, account, err)
		}
		return j
	}
	first := claim("account-01")
	sibling := claim("account-01")
	if sibling.task.Key.Region == first.task.Key.Region {
		t.Fatal("fixture did not claim schedules in different regions")
	}
	throttled := &provider.Failure{Kind: provider.Throttled, RetryAfter: time.Minute}
	if err := store.settleAttempt(ctx, false, first, throttled, nil); err != nil {
		t.Fatal(err)
	}
	for _, identityCheck := range []bool{true, false} {
		if retry, wait, err := store.ReserveReadRequest(ctx, sibling.task, identityCheck); err != nil || retry.IsZero() || wait < 45*time.Second {
			t.Fatalf("active sibling ignored cooldown: identity=%t retry=%v wait=%v err=%v", identityCheck, retry, wait, err)
		}
	}
	ordinary := claimAccountFixture(t, store)
	if ordinary.task.Key.Account != first.task.Key.Account {
		t.Fatalf("idle cooldown reached ordinary inventory: %+v", ordinary.task.Key)
	}
	if retry, _, err := store.ReserveReadRequest(ctx, ordinary.task, false); err != nil || !retry.IsZero() {
		t.Fatalf("idle cooldown reached ordinary inventory read budget: %v %v", retry, err)
	}
	if err := store.release(ctx, sibling, 0); err != nil {
		t.Fatal(err)
	}
	other := claim("account-04")
	if retry, _, err := store.ReserveReadRequest(ctx, other.task, false); err != nil || !retry.IsZero() {
		t.Fatalf("another account was delayed: %v %v", retry, err)
	}
	claim("account-02")
	if j, err := store.claimIdleAnalysis(ctx, time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("another replica claimed cooled work: %+v %v", j.task.Key, err)
	}
	dispatchExec(t, db, `UPDATE cmp_idle_read_cooldowns SET cooldown_until=clock_timestamp()`)
	resumed := claim("account-01")
	if err := store.settleAttempt(ctx, true, first, throttled, nil); err != nil {
		t.Fatal(err)
	}
	if retry, _, err := store.ReserveReadRequest(ctx, resumed.task, false); err != nil || !retry.IsZero() {
		t.Fatalf("a completed old claim renewed cooldown: %v %v", retry, err)
	}
	if err := store.settleAttempt(ctx, true, resumed, throttled, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.claimIdleAnalysis(ctx, time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("graceful stop discarded a confirmed cooldown: %v", err)
	}
	dispatchExec(t, db, `UPDATE cmp_idle_read_cooldowns SET cooldown_until=clock_timestamp()`)
	revoked := claim("account-01")
	dispatchExec(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1 WHERE account_id='account-01'`)
	if err := store.settleAttempt(ctx, true, revoked, throttled, nil); err != nil {
		t.Fatal(err)
	}
	claim("account-01")
}
