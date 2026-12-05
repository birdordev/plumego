package controller

import (
	"context"
	"database/sql"
	"sync"
)

const inventorySlotsPerProcess = 4
const inventorySlotsPerTenant = inventorySlotsPerProcess - 1

type inventoryTenantSlots struct {
	claimGate chan struct{}
	mu        sync.Mutex
	active    map[string]int
}

func newInventoryTenantSlots() *inventoryTenantSlots {
	return &inventoryTenantSlots{claimGate: make(chan struct{}, 1), active: make(map[string]int)}
}

func (s *inventoryTenantSlots) claim(ctx context.Context, fetch func(sql.NullString) (job, error)) (job, error) {
	if s == nil {
		return fetch(sql.NullString{})
	}
	// 领取串行化使按租户筛选和登记槽位成为一个决策。执行任务和通知观察者在领取之后进行。
	select {
	case s.claimGate <- struct{}{}:
		defer func() { <-s.claimGate }()
	case <-ctx.Done():
		return job{}, ctx.Err()
	}
	j, err := fetch(s.excludedTenant())
	if err == nil {
		s.mu.Lock()
		s.active[j.task.Key.Tenant]++
		s.mu.Unlock()
	}
	return j, err
}

func (s *inventoryTenantSlots) excludedTenant() sql.NullString {
	s.mu.Lock()
	defer s.mu.Unlock()
	for tenant, active := range s.active {
		if active >= inventorySlotsPerTenant {
			return sql.NullString{String: tenant, Valid: true}
		}
	}
	return sql.NullString{}
}

func (s *inventoryTenantSlots) release(tenant string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[tenant] == 1 {
		delete(s.active, tenant)
	} else {
		s.active[tenant]--
	}
}
