package cloud

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/inventory"
	"with-cloud-manager/internal/provider"
)

type scheduledReadBudget struct {
	store           controller.Store
	task            controller.Task
	started         atomic.Bool
	identityStarted atomic.Bool
}

func (g *scheduledReadBudget) check(ctx context.Context, identityCheck bool) error {
	first := identityCheck || !g.started.Swap(true)
	return g.reserve(ctx, identityCheck, first, time.Minute)
}

func (g *scheduledReadBudget) checkSession(ctx context.Context, identityCheck bool) error {
	if identityCheck {
		// 同轮认证可能需要多个请求，每个请求计费，后续请求可等待完整的配置间隔。
		return g.reserve(ctx, true, !g.identityStarted.Swap(true), 61*time.Second)
	}
	return g.reserve(ctx, false, !g.started.Swap(true), 61*time.Second)
}

func (g *scheduledReadBudget) reserve(ctx context.Context, identityCheck, first bool, maxWait time.Duration) error {
	waitUntil := time.Now().Add(maxWait)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(waitUntil) {
		waitUntil = deadline
	}
	for {
		retryAt, wait, err := g.store.ReserveReadRequest(ctx, g.task, identityCheck)
		if errors.Is(err, controller.ErrStale) {
			return inventory.ErrStale
		}
		if err != nil {
			return err
		}
		if wait == 0 {
			return ctx.Err()
		}
		if first || time.Until(waitUntil) <= wait {
			return &provider.InventoryReadDeferred{RetryAt: retryAt}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

type scheduledDiscovery struct {
	provider.Discovery
	budget *scheduledReadBudget
}

func (d scheduledDiscovery) Discover(ctx context.Context, scope provider.Scope, cursor string) (provider.Page, error) {
	d.budget.started.Store(false)
	return d.Discovery.Discover(ctx, scope, cursor)
}
