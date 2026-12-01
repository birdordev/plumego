package billingservice

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"with-cloud-manager/internal/billing"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/pgretry"
)

const (
	billingPollInterval       = 2 * time.Second
	maxBillingDatabaseBackoff = 16 * time.Second
	maxBillingPulls           = 2
)

type billingPullAccount struct{ tenant, account string }

type billingDatabaseRetry struct {
	nextAt time.Time
	delay  time.Duration
}

type billingPullResult struct {
	source int
	key    billing.Key
	status billing.PullStatus
	err    error
}

func RunBillingPullController(ctx context.Context, plan billingPullPlan, calendarNow func() time.Time) (runErr error) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	results := make(chan billingPullResult, maxBillingPulls)
	defer func() {
		cancel()
		workers.Wait()
		close(results)
		for result := range results {
			if errors.Is(result.err, billing.ErrPullRelease) && !errors.Is(runErr, billing.ErrPullRelease) {
				runErr = errors.Join(runErr, billing.ErrPullRelease)
			}
		}
	}()
	ticker := time.NewTicker(billingPollInterval)
	defer ticker.Stop()
	active := make(map[billingPullAccount]struct{}, maxBillingPulls)
	databaseRetries := make(map[billingPullAccount]billingDatabaseRetry)
	var cursor int
	for ctx.Err() == nil {
		if err := plan.Refresh(calendarNow()); err != nil {
			return err
		}
		now := time.Now()
		for checked := 0; checked < len(plan.Sources) && len(active) < maxBillingPulls; checked++ {
			index := cursor
			cursor = (cursor + 1) % len(plan.Sources)
			source := &plan.Sources[index]
			account := billingPullAccount{tenant: source.job.Tenant, account: source.job.Account}
			if _, running := active[account]; running {
				continue
			}
			if now.Before(databaseRetries[account].nextAt) {
				continue
			}
			job, due := nextBillingPull(source.Bills, now)
			if !due {
				continue
			}
			active[account] = struct{}{}
			workers.Go(func() {
				status, err := job.puller.RunOnce(ctx, false)
				results <- billingPullResult{source: index, key: job.key, status: status, err: err}
			})
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case result := <-results:
			if errors.Is(result.err, billing.ErrPullRelease) {
				return billing.ErrPullRelease
			}
			if ctx.Err() != nil {
				return nil
			}
			account := billingPullAccount{tenant: result.key.Tenant, account: result.key.Account}
			delete(active, account)
			if pgretry.Retryable(result.err) {
				if len(databaseRetries) == 0 {
					slog.WarnContext(ctx, "billing pulls deferred by database errors")
				}
				delay := min(max(billingPollInterval, databaseRetries[account].delay*2), maxBillingDatabaseBackoff)
				databaseRetries[account] = billingDatabaseRetry{nextAt: time.Now().Add(delay), delay: delay}
				continue
			}
			if err := result.reschedule(plan.Sources[result.source].Bills); err != nil {
				return err
			}
			if _, backingOff := databaseRetries[account]; backingOff {
				delete(databaseRetries, account)
				if len(databaseRetries) == 0 {
					slog.InfoContext(ctx, "billing database access recovered")
				}
			}
		}
	}
	return nil
}

func nextBillingPull(bills []ScheduledBill, now time.Time) (ScheduledBill, bool) {
	var selected ScheduledBill
	var found bool
	for _, bill := range bills {
		if !now.Before(bill.Next) && (!found || bill.Next.Before(selected.Next)) {
			selected, found = bill, true
		}
	}
	return selected, found
}

func (r billingPullResult) reschedule(bills []ScheduledBill) error {
	now := time.Now()
	next := r.status.NextAt
	var cooldown *billing.PullAccountCooldown
	switch {
	case errors.As(r.err, &cooldown):
		next = cooldown.RetryAt
	case errors.Is(r.err, billing.ErrPullAccountBusy):
		next = now.Add(billingPollInterval)
	case errors.Is(r.err, identity.ErrForbidden), errors.Is(r.err, billing.ErrPullProfile), errors.Is(r.err, billing.ErrPullLease):
		next = now.Add(time.Minute)
	case r.err != nil:
		return errors.New("billing pull controller state unavailable")
	case next.Before(now.Add(billingPollInterval)):
		next = now.Add(billingPollInterval)
	}
	for i := range bills {
		if bills[i].key == r.key {
			bills[i].Next = next
			break
		}
	}
	return nil
}
