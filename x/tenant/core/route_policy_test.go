package tenant

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestInMemoryRoutePolicyStore(t *testing.T) {
	store := NewInMemoryRoutePolicyStore()
	ctx := t.Context()

	_, err := store.RoutePolicy(ctx, "missing")
	if err != ErrRoutePolicyNotFound {
		t.Fatalf("expected ErrRoutePolicyNotFound, got %v", err)
	}

	policy := RoutePolicy{
		TenantID: "t-1",
		Strategy: "weighted",
		Payload:  []byte(`{"rules":[]}`),
	}
	if err := store.SetRoutePolicy(ctx, policy); err != nil {
		t.Fatalf("set failed: %v", err)
	}

	got, err := store.RoutePolicy(ctx, "t-1")
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if got.TenantID != "t-1" || got.Strategy != "weighted" {
		t.Fatalf("unexpected policy: %+v", got)
	}
}

func TestCachedRoutePolicyProvider(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		provider := &testRoutePolicyProvider{}
		cache := NewInMemoryRoutePolicyCache(10, 50*time.Millisecond)
		cached := NewCachedRoutePolicyProvider(provider, cache)

		_, err := cached.RoutePolicy(ctx, "t-1")
		if err != nil {
			t.Fatalf("first call failed: %v", err)
		}
		_, err = cached.RoutePolicy(ctx, "t-1")
		if err != nil {
			t.Fatalf("second call failed: %v", err)
		}
		if provider.calls != 1 {
			t.Fatalf("expected 1 provider call, got %d", provider.calls)
		}

		if err := cached.Invalidate(ctx, "t-1"); err != nil {
			t.Fatalf("invalidate failed: %v", err)
		}
		_, _ = cached.RoutePolicy(ctx, "t-1")
		if provider.calls != 2 {
			t.Fatalf("expected 2 provider calls after invalidate, got %d", provider.calls)
		}

		time.Sleep(60 * time.Millisecond)
		_, _ = cached.RoutePolicy(ctx, "t-1")
		if provider.calls != 3 {
			t.Fatalf("expected cache refresh after ttl, got %d", provider.calls)
		}
	})
}

func TestInMemoryRoutePolicyCache_ExpiredReadLeavesEntryForEviction(t *testing.T) {
	ctx := t.Context()
	cache := NewInMemoryRoutePolicyCache(1, time.Hour)
	cache.entries["tenant"] = routePolicyCacheEntry{
		policy:    RoutePolicy{Strategy: "old"},
		expiresAt: time.Now().Add(-time.Hour),
	}
	if _, ok := cache.Get(ctx, "tenant"); ok {
		t.Fatal("expired policy was returned")
	}
	if _, ok := cache.entries["tenant"]; !ok {
		t.Fatal("Get removed an expired entry")
	}
	if err := cache.Set(ctx, "tenant", RoutePolicy{Strategy: "new"}); err != nil {
		t.Fatal(err)
	}
	if got, ok := cache.Get(ctx, "tenant"); !ok || got.Strategy != "new" {
		t.Fatalf("refreshed policy = %+v, found = %v", got, ok)
	}
	if err := cache.Set(ctx, "other", RoutePolicy{Strategy: "new"}); err != nil {
		t.Fatal(err)
	}
	if got := len(cache.entries); got != 1 {
		t.Errorf("cache size = %d, want 1", got)
	}
}

func TestInMemoryRoutePolicyCache_EvictExpiredFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		maxSize := 3
		// Use a tiny TTL so the pre-filled entries expire immediately.
		cache := NewInMemoryRoutePolicyCache(maxSize, 1*time.Millisecond)
		policy := RoutePolicy{TenantID: "x", Strategy: "weighted"}

		for i := 0; i < maxSize; i++ {
			id := string(rune('a' + i))
			_ = cache.Set(ctx, id, RoutePolicy{TenantID: id})
		}

		// Wait for all entries to expire.
		time.Sleep(5 * time.Millisecond)

		// Adding a new entry should evict an expired one, not fail.
		if err := cache.Set(ctx, "new", policy); err != nil {
			t.Fatalf("Set failed: %v", err)
		}
		cache.mu.RLock()
		size := len(cache.entries)
		_, hasNew := cache.entries["new"]
		cache.mu.RUnlock()

		if !hasNew {
			t.Error("new entry should be present after eviction")
		}
		if size > maxSize {
			t.Errorf("cache size %d exceeds maxSize %d", size, maxSize)
		}
	})
}

func TestInMemoryRoutePolicyCache_EvictArbitraryWhenNoneExpired(t *testing.T) {
	ctx := t.Context()
	maxSize := 3
	cache := NewInMemoryRoutePolicyCache(maxSize, 1*time.Hour)

	for i := 0; i < maxSize; i++ {
		id := string(rune('a' + i))
		_ = cache.Set(ctx, id, RoutePolicy{TenantID: id})
	}

	if err := cache.Set(ctx, "new", RoutePolicy{TenantID: "new"}); err != nil {
		t.Fatalf("Set failed: %v", err)
	}
	cache.mu.RLock()
	size := len(cache.entries)
	_, hasNew := cache.entries["new"]
	cache.mu.RUnlock()

	if !hasNew {
		t.Error("new entry should be present")
	}
	if size > maxSize {
		t.Errorf("cache size %d exceeds maxSize %d", size, maxSize)
	}
}

type testRoutePolicyProvider struct {
	calls int
}

func (p *testRoutePolicyProvider) RoutePolicy(ctx context.Context, tenantID string) (RoutePolicy, error) {
	p.calls++
	return RoutePolicy{
		TenantID:  tenantID,
		Strategy:  "weighted",
		Payload:   []byte(`{"rules":[]}`),
		UpdatedAt: time.Now().UTC(),
	}, nil
}

func TestInMemoryRoutePolicySnapshots(t *testing.T) {
	for _, name := range []string{"store", "cache"} {
		t.Run(name, func(t *testing.T) {
			const tenantID = "sample"
			save, read := routePolicyFixture(t, name, tenantID)

			if err := save(RoutePolicy{TenantID: tenantID}); err != nil {
				t.Fatal(err)
			}
			if got := read(); got.Payload != nil || got.Metadata != nil {
				t.Errorf("nil values were replaced: %+v", got)
			}
			empty := RoutePolicy{TenantID: tenantID, Payload: []byte{}, Metadata: map[string]string{}}
			if err := save(empty); err != nil {
				t.Fatal(err)
			}
			if got := read(); got.Payload == nil || len(got.Payload) != 0 || got.Metadata == nil || len(got.Metadata) != 0 {
				t.Errorf("empty values were replaced: %+v", got)
			}

			input := RoutePolicy{
				TenantID:  tenantID,
				Strategy:  "weighted",
				UpdatedAt: time.Now().UTC(),
				Payload:   []byte("original"),
				Metadata:  map[string]string{"key": "value"},
			}
			if err := save(input); err != nil {
				t.Fatal(err)
			}
			input.Payload[0] = 'x'
			input.Metadata["key"] = "changed"
			first := read()
			if first.TenantID != tenantID || first.Strategy != input.Strategy || first.UpdatedAt != input.UpdatedAt ||
				string(first.Payload) != "original" || first.Metadata["key"] != "value" {
				t.Fatalf("unexpected policy after input mutation: %+v", first)
			}
			first.Payload[0] = 'y'
			first.Metadata["key"] = "changed again"
			if got := read(); string(got.Payload) != "original" || got.Metadata["key"] != "value" {
				t.Errorf("unexpected policy after result mutation: %+v", got)
			}
		})
	}
}

func routePolicyFixture(t *testing.T, name, tenantID string) (func(RoutePolicy) error, func() RoutePolicy) {
	t.Helper()
	ctx := t.Context()

	var save func(RoutePolicy) error
	var read func() RoutePolicy
	if name == "store" {
		store := NewInMemoryRoutePolicyStore()
		save = func(policy RoutePolicy) error { return store.SetRoutePolicy(ctx, policy) }
		read = func() RoutePolicy {
			policy, err := store.RoutePolicy(ctx, tenantID)
			if err != nil {
				t.Fatal(err)
			}
			return policy
		}
	} else {
		cache := NewInMemoryRoutePolicyCache(2, time.Hour)
		save = func(policy RoutePolicy) error { return cache.Set(ctx, tenantID, policy) }
		read = func() RoutePolicy {
			policy, ok := cache.Get(ctx, tenantID)
			if !ok {
				t.Fatal("cached policy missing")
			}
			return policy
		}
	}
	return save, read
}

func TestInMemoryRoutePolicyCache_RefreshDoesNotEvict(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		cache := NewInMemoryRoutePolicyCache(2, time.Hour)
		set := func(id, strategy string) {
			t.Helper()
			if err := cache.Set(ctx, id, RoutePolicy{TenantID: id, Strategy: strategy}); err != nil {
				t.Fatal(err)
			}
		}
		set("refresh", "original")
		set("other", "original")
		time.Sleep(30 * time.Minute)
		for range 8 {
			set("refresh", "updated")
			if policy, ok := cache.Get(ctx, "other"); !ok || policy.Strategy != "original" || len(cache.entries) != 2 {
				t.Fatal("refresh evicted or changed the other live policy")
			}
		}

		time.Sleep(31 * time.Minute)
		if _, ok := cache.Get(ctx, "other"); ok {
			t.Fatal("other policy should be expired")
		}
		if policy, ok := cache.Get(ctx, "refresh"); !ok || policy.Strategy != "updated" {
			t.Fatal("refresh did not replace the policy and extend its TTL")
		}
		set("refresh", "updated again")
		if _, exists := cache.entries["other"]; !exists || len(cache.entries) != 2 {
			t.Fatal("refresh evicted the expired policy before inserting a new key")
		}

		set("new", "new")
		if _, exists := cache.entries["other"]; exists || len(cache.entries) != 2 {
			t.Fatal("insert did not evict the expired policy")
		}
		if policy, ok := cache.Get(ctx, "refresh"); !ok || policy.Strategy != "updated again" {
			t.Fatal("insert evicted the refreshed policy")
		}
	})
}

type failingRoutePolicyCache struct {
	RoutePolicyCache
	fillErr   error
	deleteErr error
	fills     int
}

func (*failingRoutePolicyCache) Get(context.Context, string) (RoutePolicy, bool) {
	return RoutePolicy{}, false
}
func (c *failingRoutePolicyCache) Set(context.Context, string, RoutePolicy) error {
	c.fills++
	return c.fillErr
}
func (c *failingRoutePolicyCache) Delete(context.Context, string) error { return c.deleteErr }

func TestCachedRoutePolicyBestEffortFill(t *testing.T) {
	cache := &failingRoutePolicyCache{fillErr: errors.New("cache fill"), deleteErr: errors.New("cache delete")}
	store := NewInMemoryRoutePolicyStore()
	policy := RoutePolicy{TenantID: "tenant", Strategy: "weighted"}
	if err := store.SetRoutePolicy(t.Context(), policy); err != nil {
		t.Fatal(err)
	}
	provider := NewCachedRoutePolicyProvider(store, cache)
	if got, err := provider.RoutePolicy(t.Context(), policy.TenantID); err != nil || got.Strategy != policy.Strategy || cache.fills != 1 {
		t.Fatalf("policy=%+v fills=%d err=%v", got, cache.fills, err)
	}
	if _, err := provider.RoutePolicy(t.Context(), "missing"); !errors.Is(err, ErrRoutePolicyNotFound) || cache.fills != 1 {
		t.Fatalf("provider failure=%v fills=%d", err, cache.fills)
	}
	if err := provider.Invalidate(t.Context(), policy.TenantID); !errors.Is(err, cache.deleteErr) {
		t.Fatalf("invalidate: %v", err)
	}
}

func TestDeleteRoutePolicyIsScopedToTenant(t *testing.T) {
	ctx := t.Context()
	store := NewInMemoryRoutePolicyStore()
	for _, id := range []string{"removed", "kept"} {
		if err := store.SetRoutePolicy(ctx, RoutePolicy{TenantID: id, Strategy: "weighted"}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := store.DeleteRoutePolicy(ctx, "removed"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RoutePolicy(ctx, "removed"); !errors.Is(err, ErrRoutePolicyNotFound) {
		t.Errorf("deleted tenant error=%v", err)
	}
	if got, err := store.RoutePolicy(ctx, "kept"); err != nil || got.TenantID != "kept" || got.Strategy != "weighted" {
		t.Errorf("other tenant = %+v, %v", got, err)
	}
}
