package controller

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryEventDuringLeaseAndBackoff(t *testing.T) {
	db, store := eventScheduleFixture(t)
	ctx := t.Context()
	submitScheduledEvent(t, store, "start")
	first := claimAccountFixture(t, store)
	var delivery sync.WaitGroup
	failures := make(chan error, 8)
	for n := range cap(failures) {
		delivery.Go(func() {
			_, err := store.SubmitInventoryEvent(ctx, eventFixtureToken, eventFixtureScope(), "account-01",
				InventoryEvent{ID: fmt.Sprintf("during:%d", n), Region: "region-1", Kind: provider.Instance})
			if err != nil {
				failures <- err
			}
		})
	}
	delivery.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}
	timing := eventScheduleTiming(t, db)
	if !timing.Leased || !timing.Pending || timing.Fence != first.fence || timing.Revision != 1 {
		t.Fatalf("event interrupted the active lease or lost its follow-up: %+v", timing)
	}
	if err := store.finish(ctx, first, attemptResult{outcome: "throttled", delay: time.Minute, reason: "throttled", failures: 1}, nil); err != nil {
		t.Fatal(err)
	}
	before := eventScheduleTiming(t, db)
	submitScheduledEvent(t, store, "throttled")
	after := eventScheduleTiming(t, db)
	if !after.Pending || after.Due || !after.At.Equal(before.At) {
		t.Fatalf("new event shortened backoff or lost the follow-up: %+v / %+v", before, after)
	}
	requireNoAccountClaim(t, store)
	dispatchExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp() WHERE schedule_id=$1`, first.id)
	dispatchExec(t, db, `UPDATE cmp_inventory_account_dispatch SET cooldown_until=statement_timestamp()`)
	second := claimAccountFixture(t, store)
	finishEventSchedule(t, store, second)
	after = eventScheduleTiming(t, db)
	if !after.Due || after.Pending || after.Leased {
		t.Fatalf("coalesced follow-up was not released: %+v", after)
	}
	third := claimAccountFixture(t, store)
	finishEventSchedule(t, store, third)
	requireNoAccountClaim(t, store)
}

func TestAcceptanceInventoryEventPreservesResumedCheckpoint(t *testing.T) {
	db, store := eventScheduleFixture(t)
	dispatchExec(t, db, `INSERT INTO cmp_inventory_scopes
		(tenant_id,account_id,region,kind,credential_revision,lease_until,running,cursor,pages)
		VALUES ('tenant','account-01','region-1','instance',1,statement_timestamp(),true,'page-2',1)`)
	submitScheduledEvent(t, store, "lost-worker")
	leased := claimAccountFixture(t, store)
	var cursor string
	err := db.QueryRowContext(t.Context(), `SELECT cursor FROM cmp_inventory_scopes
		WHERE (tenant_id,account_id,region,kind)=('tenant','account-01','region-1','instance')`).Scan(&cursor)
	if err != nil || cursor != "page-2" {
		t.Fatalf("loss of checkpoint: %q %v", cursor, err)
	}
	dispatchExec(t, db, "UPDATE cmp_inventory_scopes SET running=false,cursor=''")
	finishEventSchedule(t, store, leased)
	next := claimAccountFixture(t, store)
	if next.id != leased.id || next.fence <= leased.fence {
		t.Fatalf("expected a fresh scan after successful checkpoint resume: %+v", next)
	}
	finishEventSchedule(t, store, next)
	requireNoAccountClaim(t, store)
}

const eventFixtureToken = "fixture-readonly-inventory-event-source"

func eventFixtureScope() identity.Scope { return identity.Scope{Tenant: "tenant", Project: "project"} }

func eventScheduleFixture(t *testing.T) (*sql.DB, Store) {
	t.Helper()
	db, store := prepareAccountDispatch(t, 1)
	for _, migrate := range []func(context.Context, *sql.DB) error{inventory.Migrate, identity.MigrateServiceTokens} {
		if err := migrate(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	dispatchExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp()+interval '1 hour';
		INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES ('tenant','source','service','fixture','source');
		INSERT INTO cmp_memberships(tenant_id,project_id,principal_id,role) VALUES ('tenant','project','source','viewer');
		INSERT INTO cmp_inventory_event_sources(tenant_id,project_id,account_id,principal_id,active)
		VALUES ('tenant','project','account-01','source',true)`)
	sum := sha256.Sum256([]byte(eventFixtureToken))
	dispatchExec(t, db, `INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
		VALUES ($1,'tenant','source',now()+interval '1 hour')`, sum[:])
	return db, store
}

func submitScheduledEvent(t *testing.T, store Store, id string) {
	t.Helper()
	receipt, err := store.SubmitInventoryEvent(t.Context(), eventFixtureToken, eventFixtureScope(), "account-01",
		InventoryEvent{ID: id, Region: "region-1", Kind: provider.Instance})
	if err != nil || receipt.Duplicate {
		t.Fatalf("submit event %s: %+v %v", id, receipt, err)
	}
}

type scheduleTiming struct {
	At                   time.Time
	Fence, Revision      int64
	Pending, Leased, Due bool
}

func eventScheduleTiming(t *testing.T, db *sql.DB) scheduleTiming {
	t.Helper()
	var result scheduleTiming
	err := db.QueryRowContext(t.Context(), `SELECT next_at,fence,config_revision,event_refresh_pending,lease_until IS NOT NULL,
		next_at<=statement_timestamp() FROM cmp_inventory_schedules
		WHERE (tenant_id,account_id,region,kind)=('tenant','account-01','region-1','instance')`).
		Scan(&result.At, &result.Fence, &result.Revision, &result.Pending, &result.Leased, &result.Due)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func finishEventSchedule(t *testing.T, store Store, item job) {
	t.Helper()
	if err := store.finish(t.Context(), item, attemptResult{outcome: "success", delay: time.Hour}, nil); err != nil {
		t.Fatal(err)
	}
}
