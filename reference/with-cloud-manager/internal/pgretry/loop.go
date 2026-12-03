package pgretry

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"
)

const QueryTimeout = 5 * time.Second

// Run 在可恢复的数据库故障期间保留后台循环。
func Run(ctx context.Context, component string, step func(context.Context) (bool, error)) error {
	failures := 0
	for ctx.Err() == nil {
		worked, err := step(ctx)
		if err != nil {
			retryable := Retryable(err)
			if stopped := ctx.Err(); stopped != nil {
				if errors.Is(err, stopped) || retryable {
					return nil
				}
				return err
			}
			if !retryable {
				return err
			}
			if failures == 0 {
				slog.WarnContext(ctx, "background database access interrupted", "component", component)
			}
			failures = min(failures+1, 6)
			if !wait(ctx, retryDelay(failures, 250*time.Millisecond, 5*time.Second)) {
				return nil
			}
			continue
		}
		if failures != 0 {
			failures = 0
			slog.InfoContext(ctx, "background database access recovered", "component", component)
		}
		if !worked && !wait(ctx, time.Second) {
			return nil
		}
	}
	return nil
}

// Settle 以同一完成结果重试有限的数据库操作。调用者负责用原租约限制重复提交。
func Settle(parent context.Context, commit func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), QueryTimeout)
	defer cancel()
	return Retry(ctx, commit)
}

// Retry 在调用方的期限内重试可重复提交的数据库操作。
func Retry(ctx context.Context, commit func(context.Context) error) error {
	for attempt := 1; ; attempt++ {
		err := commit(ctx)
		if !Retryable(err) || !wait(ctx, retryDelay(attempt, 100*time.Millisecond, 500*time.Millisecond)) {
			return err
		}
	}
}

func retryDelay(attempt int, base, limit time.Duration) time.Duration {
	delay := min(base<<min(attempt-1, 5), limit)
	return delay - time.Duration(rand.Int64N(int64(delay/2)))
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
