package billing

import (
	"errors"
	"testing"
	"time"

	"with-cloud-manager/internal/identity"
)

func TestBillingReadBudgetSharedAcrossPeriods(t *testing.T) {
	store, job, reader := pullDBFixture(t)
	ctx := t.Context()
	first := requirePuller(t, store, job, reader)
	firstClaim, err := first.claim(ctx, false)
	if err != nil || firstClaim.token == "" {
		t.Fatalf("first pull lease: %+v %v", firstClaim, err)
	}
	job.Period = "2026-12"
	second := requirePuller(t, store, job, reader)
	secondClaim, err := second.claim(ctx, false)
	if err != nil || secondClaim.token == "" {
		t.Fatalf("second pull lease: %+v %v", secondClaim, err)
	}
	if _, err := store.db.ExecContext(ctx, `INSERT INTO cmp_billing_read_budgets
		(provider,tenant_id,account_id,region,source,method,min_interval_ms) VALUES
		('alibaba-ecs','','','*','','*',60000),
		('alibaba-ecs','tenant','cloud','cn-hangzhou','native','head',30000),
		('alibaba-ecs','tenant','cloud','cn-hangzhou','native','get',30000)`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := first.reserveReadRequest(ctx, secondClaim, "head"); !errors.Is(err, ErrPullLease) {
		t.Fatalf("a lease from another period obtained a token: %v", err)
	}
	type reservation struct {
		retry time.Time
		wait  time.Duration
		err   error
	}
	start := make(chan struct{})
	results := make(chan reservation, 2)
	reserve := func(p Puller, claim pullClaim) {
		<-start
		retry, wait, err := p.reserveReadRequest(ctx, claim, "head")
		results <- reservation{retry: retry, wait: wait, err: err}
	}
	go reserve(first, firstClaim)
	go reserve(second, secondClaim)
	close(start)
	allowed := 0
	for range 2 {
		got := <-results
		switch {
		case got.err != nil:
			t.Fatal(got.err)
		case got.retry.IsZero() && got.wait == 0:
			allowed++
		case !got.retry.IsZero() && got.wait > 50*time.Second:
		default:
			t.Fatalf("unexpected read budget decision: %+v", got)
		}
	}
	if allowed != 1 {
		t.Fatalf("shared vendor rule allowed %d concurrent requests", allowed)
	}
	var advanced int
	if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM cmp_billing_read_budgets WHERE isfinite(next_at)").Scan(&advanced); err != nil || advanced != 2 {
		t.Fatalf("overlapping rules were not consumed together: %d %v", advanced, err)
	}
	var scheduled time.Time
	if err := store.db.QueryRowContext(ctx, `UPDATE cmp_billing_pull_jobs SET next_at=clock_timestamp()+interval '10 minutes'
		WHERE job_id=$1 RETURNING next_at`, first.id).Scan(&scheduled); err != nil {
		t.Fatal(err)
	}
	deferred, err := first.deferRead(ctx, firstClaim, scheduled.Add(-time.Minute))
	if err != nil || !deferred.NextAt.Equal(scheduled) || deferred.Outcome != "deferred" || deferred.AttemptedAt != nil {
		t.Fatalf("a forced deferral shortened the previous schedule: %+v %v", deferred, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE cmp_cloud_accounts SET credential_revision=credential_revision+1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := second.reserveReadRequest(ctx, secondClaim, "get"); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("stale credentials used the read budget: %v", err)
	}
}
