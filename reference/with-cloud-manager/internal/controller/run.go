package controller

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/pgretry"
	"with-cloud-manager/internal/provider"
)

// Publish 在租约保护下提交结果。重试事务时可再次调用，厂商请求在 Execute 内完成。
type Publish func(context.Context, *sql.Tx) error

type Execute func(context.Context, Task) (Publish, error)

type schedulePool uint8

const (
	inventoryPool schedulePool = iota
	workloadWatchPool
	idleAnalysisPool
)

func (s Store) Run(ctx context.Context, execute Execute) error {
	return s.run(ctx, execute, inventoryPool)
}

// RunInventory 保留一个执行槽给当前未占满配额的租户。
func (s Store) RunInventory(ctx context.Context, execute Execute) error {
	s.inventorySlots = newInventoryTenantSlots()
	return s.runConcurrent(ctx, execute, inventoryPool, inventorySlotsPerProcess)
}

func (s Store) RunIdleAnalysis(ctx context.Context, execute Execute) error {
	return s.run(ctx, execute, idleAnalysisPool)
}

func (s Store) RunWorkloadWatch(ctx context.Context, execute Execute) error {
	return s.runConcurrent(ctx, execute, workloadWatchPool, 4)
}

func (s Store) runConcurrent(parent context.Context, execute Execute, pool schedulePool, slots int) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	var workers sync.WaitGroup
	for range slots {
		workers.Go(func() {
			if err := s.run(ctx, execute, pool); err != nil {
				cancel(err)
			}
		})
	}
	workers.Wait()
	cause := context.Cause(ctx)
	if parent.Err() != nil && errors.Is(cause, context.Cause(parent)) {
		return nil
	}
	return cause
}

func (s Store) run(ctx context.Context, execute Execute, pool schedulePool) error {
	return pgretry.Run(ctx, "inventory scheduler", func(ctx context.Context) (bool, error) {
		return s.step(ctx, execute, pool)
	})
}

func (s Store) step(ctx context.Context, execute Execute, pool schedulePool) (bool, error) {
	lease, timeout := 11*time.Minute, 9*time.Minute
	switch pool {
	case workloadWatchPool:
		lease, timeout = 4*time.Minute, 3*time.Minute
	case idleAnalysisPool:
		lease, timeout = 2*time.Minute, 90*time.Second
	}
	claim, cancelClaim := context.WithTimeout(ctx, pgretry.QueryTimeout)
	j, err := s.claim(claim, lease, pool)
	cancelClaim()
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if s.inventorySlots != nil {
		defer s.inventorySlots.release(j.task.Key.Tenant)
	}
	attempt, cancel := context.WithTimeout(ctx, timeout)
	publish, executionErr := execute(attempt, j.task)
	if executionErr == nil {
		executionErr = attempt.Err()
	}
	partialBucketBatch := isBucketSettingSchedule(j.task.ScheduleKind) && provider.IsFailure(executionErr, provider.Throttled) && attempt.Err() == nil
	if executionErr != nil && !partialBucketBatch {
		publish = nil
	}
	cancel()
	return true, pgretry.Settle(ctx, func(cleanup context.Context) error {
		return s.settleAttempt(cleanup, ctx.Err() != nil, j, executionErr, publish)
	})
}

func (s Store) settleAttempt(ctx context.Context, stopping bool, j job, executionErr error, publish Publish) error {
	var deferred *provider.InventoryReadDeferred
	if errors.As(executionErr, &deferred) && !provider.IsFailure(executionErr, provider.Throttled) {
		if err := s.deferReadBudget(ctx, j, deferred.RetryAt); errors.Is(err, ErrStale) {
			return s.release(ctx, j, 0)
		} else {
			return err
		}
	}
	result := nextAttempt(j, executionErr)
	if stopping {
		return s.release(ctx, j, accountCooldown(result.outcome, result.delay))
	}
	err := s.finish(ctx, j, result, publish)
	if publish != nil && errors.Is(err, inventory.ErrStale) {
		result = nextAttempt(j, err)
		err = s.finish(ctx, j, result, nil)
	}
	if errors.Is(err, ErrStale) {
		return s.release(ctx, j, accountCooldown(result.outcome, result.delay))
	}
	return err
}

type attemptResult struct {
	outcome, reason string
	delay           time.Duration
	failures        int
}

func nextAttempt(j job, cause error) attemptResult {
	if cause == nil {
		if j.task.ScheduleKind == WorkloadWatchScheduleKind {
			return attemptResult{outcome: "success", delay: time.Second}
		}
		return attemptResult{outcome: "success", delay: j.interval}
	}
	failures := min(j.failures+1, 16)
	delay := min(15*time.Second<<min(failures-1, 6), 15*time.Minute)
	var failure *provider.Failure
	if j.task.ScheduleKind == IdleScheduleKind {
		delay = max(delay, time.Minute)
	}
	if errors.As(cause, &failure) && failure.Kind == provider.Throttled {
		return attemptResult{outcome: "throttled", reason: "throttled", delay: max(delay, min(failure.RetryAfter, 24*time.Hour)), failures: failures}
	}
	return attemptResult{outcome: "failure", reason: scheduleFailureReason(cause, failure), delay: delay, failures: failures}
}

func scheduleFailureReason(cause error, failure *provider.Failure) string {
	switch {
	case errors.Is(cause, inventory.ErrStale):
		return "stale_scope"
	case errors.Is(cause, provider.ErrInventoryCursorLoop):
		return "cursor_loop"
	case errors.Is(cause, context.DeadlineExceeded):
		return "deadline_exceeded"
	}
	if failure != nil {
		switch failure.Kind {
		case provider.ExpiredCursor, provider.Unauthorized, provider.Transient, provider.InvalidResponse, provider.Unsupported:
			return string(failure.Kind)
		}
	}
	return "execution_failed"
}
