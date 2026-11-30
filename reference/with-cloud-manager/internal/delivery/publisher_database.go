package delivery

import (
	"context"
	"time"

	"github.com/birdordev/plumego/x/messaging/webhook"

	"with-cloud-manager/internal/pgretry"
)

func (p *Publisher) settleDelivery(ctx context.Context, c claim, result settlement) error {
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), publisherQueryTimeout)
	defer stop()
	for attempt := 1; ; attempt++ {
		// 重试同一租约的结算。已经提交或被接管的租约不会再次更新。
		_, err := p.store.settle(cleanup, c, result)
		if !pgretry.Retryable(err) ||
			!waitPublisher(cleanup, publisherDatabaseDelay(attempt, 100*time.Millisecond, 500*time.Millisecond)) {
			return err
		}
	}
}

func publisherDatabaseDelay(attempt int, base, maximum time.Duration) time.Duration {
	now := time.Now()
	return min(maximum, webhook.NextBackoff(now, attempt, base, maximum).Sub(now))
}

func waitPublisher(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
