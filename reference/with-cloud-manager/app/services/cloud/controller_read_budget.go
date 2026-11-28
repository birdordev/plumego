package cloud

import (
	"context"
	"sync/atomic"
	"time"

	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
)

type scheduledReadBudget struct {
	store   controller.Store
	task    controller.Task
	started atomic.Bool
}

func (g *scheduledReadBudget) check(ctx context.Context, identityCheck bool) error {
	first := identityCheck || !g.started.Swap(true)
	waitUntil := time.Now().Add(time.Minute)
	if deadline, ok := ctx.Deadline(); !ok || deadline.Before(waitUntil) {
		waitUntil = deadline
	}
	for {
		retryAt, wait, err := g.store.ReserveReadRequest(ctx, g.task, identityCheck)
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
