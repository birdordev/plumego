package controller

import (
	"errors"
	"testing"
	"time"
)

func TestAcceptanceInventoryReadBudgetConcurrency(t *testing.T) {
	db, store := prepareAccountDispatch(t, 4)
	ctx := t.Context()
	dispatchExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=statement_timestamp()+interval '1 hour'
		WHERE kind<>'instance' OR account_id='account-02';
		INSERT INTO cmp_inventory_read_budgets(provider,api_class,min_interval_ms) VALUES ('alibaba-ecs','inventory',60000);
		INSERT INTO cmp_inventory_read_budgets(provider,tenant_id,account_id,region,api_class,schedule_kind,min_interval_ms)
		VALUES ('alibaba-ecs','tenant','account-01','region-1','inventory','instance',30000),
		       ('alibaba-ecs','tenant','account-04','region-1','inventory','instance',30000)`)
	a, b, c := claimAccountFixture(t, store), claimAccountFixture(t, NewStore(db)), claimAccountFixture(t, NewStore(db))
	var sameProvider []job
	var otherProvider job
	for _, item := range []job{a, b, c} {
		if item.task.Provider == "alibaba-ecs" {
			sameProvider = append(sameProvider, item)
		} else {
			otherProvider = item
		}
	}
	if len(sameProvider) != 2 || otherProvider.id == 0 {
		t.Fatalf("unexpected test accounts: %+v %+v %+v", a, b, c)
	}
	type result struct {
		item  job
		until time.Time
		wait  time.Duration
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, item := range sameProvider {
		go func() {
			<-start
			until, wait, err := NewStore(db).ReserveReadRequest(ctx, item.task, false)
			results <- result{item: item, until: until, wait: wait, err: err}
		}()
	}
	close(start)
	var delayed result
	var allowed int
	for range 2 {
		item := <-results
		switch {
		case item.err != nil:
			t.Fatal(item.err)
		case item.until.IsZero() && item.wait == 0:
			allowed++
		case !item.until.IsZero() && item.wait > 50*time.Second:
			delayed = item
		default:
			t.Fatalf("unexpected retry decision: %+v", item)
		}
	}
	if allowed != 1 || delayed.item.id == 0 {
		t.Fatalf("provider rule did not serialize replicas: allowed=%d delayed=%+v", allowed, delayed)
	}
	if retry, _, err := store.ReserveReadRequest(ctx, delayed.item.task, true); err != nil || !retry.IsZero() {
		t.Fatalf("inventory budget delayed credential check: %s %v", retry, err)
	}
	if retry, _, err := store.ReserveReadRequest(ctx, otherProvider.task, false); err != nil || !retry.IsZero() {
		t.Fatalf("provider budget crossed vendors: %s %v", retry, err)
	}
	var consumed int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_inventory_read_budgets WHERE isfinite(next_at)").Scan(&consumed); err != nil || consumed != 2 {
		t.Fatalf("deferral consumed some of its rules: count=%d err=%v", consumed, err)
	}
	if err := store.deferReadBudget(ctx, delayed.item, delayed.until); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ReserveReadRequest(ctx, delayed.item.task, false); !errors.Is(err, ErrStale) {
		t.Fatalf("yielded schedule requested another token: %v", err)
	}
	if _, _, err := store.ReserveReadRequest(ctx, delayed.item.task, true); !errors.Is(err, ErrStale) {
		t.Fatalf("yielded schedule requested an identity token: %v", err)
	}
	dispatchExec(t, db, `UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1
		WHERE (tenant_id,account_id)=($1,$2)`, otherProvider.task.Key.Tenant, otherProvider.task.Key.Account)
	if _, _, err := store.ReserveReadRequest(ctx, otherProvider.task, false); !errors.Is(err, ErrStale) {
		t.Fatalf("superseded credential obtained a token: %v", err)
	}
}
