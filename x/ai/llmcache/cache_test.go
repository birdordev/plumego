package llmcache

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/birdordev/plumego/x/ai/provider"
	"github.com/birdordev/plumego/x/ai/tokenizer"
)

func TestAudit08LLMCacheConcurrentCounters(t *testing.T) {
	ctx := t.Context()
	cache := NewMemoryCache(time.Hour, 2)
	key := &CacheKey{Hash: "present"}
	missing := &CacheKey{Hash: "missing"}
	expired := &CacheKey{Hash: "expired"}
	if err := cache.Set(ctx, key, &CacheEntry{}); err != nil {
		t.Fatal(err)
	}
	if err := cache.Set(ctx, expired, &CacheEntry{ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	const workers, calls = 8, 100
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range calls {
				if _, err := cache.Get(ctx, key); err != nil {
					t.Error(err)
				}
				if _, err := cache.Get(ctx, missing); err == nil {
					t.Error("missing entry was found")
				}
				if _, err := cache.Get(ctx, expired); err == nil {
					t.Error("expired entry was found")
				}
				_ = cache.Stats()
			}
		})
	}
	wg.Wait()
	if stats := cache.Stats(); stats.Hits != workers*calls || stats.Misses != 2*workers*calls {
		t.Errorf("unexpected concurrent counters: %+v", stats)
	}
	entry, err := cache.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if entry.HitCount != workers*calls+1 {
		t.Errorf("hit count = %d, want %d", entry.HitCount, workers*calls+1)
	}
	if err := cache.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if stats := cache.Stats(); stats != (CacheStats{}) {
		t.Errorf("stats after Clear = %+v", stats)
	}
	if _, err := cache.Get(ctx, key); err == nil {
		t.Error("cleared entry was found")
	}
}

func TestAudit08LLMCacheReplaceAtCapacity(t *testing.T) {
	ctx := t.Context()
	cache := NewMemoryCache(time.Hour, 2)
	a, b, c := &CacheKey{Hash: "a"}, &CacheKey{Hash: "b"}, &CacheKey{Hash: "c"}
	now := time.Now()
	set := func(key *CacheKey, createdAt time.Time, requestHash string) {
		t.Helper()
		if err := cache.Set(ctx, key, &CacheEntry{CreatedAt: createdAt, RequestHash: requestHash}); err != nil {
			t.Fatal(err)
		}
	}
	mustGet := func(key *CacheKey, wantHash string) {
		t.Helper()
		entry, err := cache.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if entry.RequestHash != wantHash {
			t.Errorf("entry %q has hash %q, want %q", key.Hash, entry.RequestHash, wantHash)
		}
	}
	set(a, now, "a")
	set(b, now.Add(time.Second), "old")
	set(b, now.Add(2*time.Second), "new")
	mustGet(a, "a")
	mustGet(b, "new")
	if got := cache.Stats().Evictions; got != 0 {
		t.Errorf("evictions after replacement = %d, want 0", got)
	}

	set(c, now.Add(3*time.Second), "c")
	mustGet(b, "new")
	mustGet(c, "c")
	if _, err := cache.Get(ctx, a); err == nil {
		t.Error("oldest entry was not evicted")
	}
	if got := cache.Stats().Evictions; got != 1 {
		t.Errorf("evictions after insertion = %d, want 1", got)
	}
}

func TestMemoryCacheDefaultExpiryBelongsToStoredEntry(t *testing.T) {
	ctx := t.Context()
	key := &CacheKey{Hash: "shared"}
	entry := &CacheEntry{}
	for _, ttl := range []time.Duration{time.Hour, 2 * time.Hour} {
		cache := NewMemoryCache(ttl, 1)
		before := time.Now()
		if err := cache.Set(ctx, key, entry); err != nil {
			t.Fatal(err)
		}
		after := time.Now()
		stored, err := cache.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if stored.ExpiresAt.Before(before.Add(ttl)) || stored.ExpiresAt.After(after.Add(ttl)) {
			t.Errorf("stored expiry %v outside expected range for TTL %v", stored.ExpiresAt, ttl)
		}
		if !entry.ExpiresAt.IsZero() {
			t.Errorf("caller expiry = %v, want zero", entry.ExpiresAt)
		}

		explicit := before.Add(3 * time.Hour)
		if err := cache.Set(ctx, key, &CacheEntry{ExpiresAt: explicit}); err != nil {
			t.Fatal(err)
		}
		stored, err = cache.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if !stored.ExpiresAt.Equal(explicit) || cache.Stats().Evictions != 0 {
			t.Errorf("replacement expires at %v with %d evictions, want %v and 0", stored.ExpiresAt, cache.Stats().Evictions, explicit)
		}
	}
}

func TestMemoryCache_SetGet(t *testing.T) {
	cache := NewMemoryCache(1*time.Hour, 100)

	key := &CacheKey{
		Model:  "claude-3-opus",
		Prompt: "test prompt",
		Hash:   "test-hash",
	}

	entry := &CacheEntry{
		Response: &provider.CompletionResponse{
			ID:    "resp-1",
			Model: "claude-3-opus",
			Content: []provider.ContentBlock{
				{Type: provider.ContentTypeText, Text: "test response"},
			},
		},
		Usage:     tokenizer.TokenUsage{TotalTokens: 100},
		CreatedAt: time.Now(),
	}

	// Set
	err := cache.Set(t.Context(), key, entry)
	if err != nil {
		t.Fatalf("Set() error = %v", err)
	}

	// Get
	cached, err := cache.Get(t.Context(), key)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}

	if cached.Response.ID != entry.Response.ID {
		t.Errorf("Response ID = %v, want %v", cached.Response.ID, entry.Response.ID)
	}
}

func TestMemoryCache_Miss(t *testing.T) {
	cache := NewMemoryCache(1*time.Hour, 100)

	key := &CacheKey{
		Hash: "nonexistent",
	}

	_, err := cache.Get(t.Context(), key)
	if err == nil {
		t.Error("Get() should return error for cache miss")
	}
}

func TestMemoryCache_Expiration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := NewMemoryCache(10*time.Millisecond, 100)

		key := &CacheKey{
			Hash: "test-hash",
		}

		entry := &CacheEntry{
			Response:  &provider.CompletionResponse{ID: "resp-1"},
			CreatedAt: time.Now(),
		}

		// Set
		cache.Set(t.Context(), key, entry)

		// Wait for expiration
		time.Sleep(20 * time.Millisecond)

		// Should be expired
		_, err := cache.Get(t.Context(), key)
		if err == nil {
			t.Error("Get() should return error for expired entry")
		}
	})
}

func TestMemoryCache_Eviction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := NewMemoryCache(1*time.Hour, 2) // Max 2 entries

		// Add 3 entries
		for i := 0; i < 3; i++ {
			key := &CacheKey{
				Hash: string(rune('a' + i)),
			}
			entry := &CacheEntry{
				Response:  &provider.CompletionResponse{ID: string(rune('a' + i))},
				CreatedAt: time.Now(),
			}
			cache.Set(t.Context(), key, entry)
			time.Sleep(1 * time.Millisecond) // Ensure different timestamps
		}

		stats := cache.Stats()
		if stats.Evictions != 1 {
			t.Errorf("Evictions = %v, want 1", stats.Evictions)
		}
	})
}

func TestMemoryCache_Stats(t *testing.T) {
	cache := NewMemoryCache(1*time.Hour, 100)

	key := &CacheKey{
		Hash: "test-hash",
	}

	entry := &CacheEntry{
		Response: &provider.CompletionResponse{ID: "resp-1"},
		Usage:    tokenizer.TokenUsage{TotalTokens: 100},
	}

	// Set
	cache.Set(t.Context(), key, entry)

	// Hit
	_, _ = cache.Get(t.Context(), key)

	// Miss
	missingKey := &CacheKey{Hash: "missing"}
	_, _ = cache.Get(t.Context(), missingKey)

	stats := cache.Stats()

	if stats.Hits != 1 {
		t.Errorf("Hits = %v, want 1", stats.Hits)
	}

	if stats.Misses != 1 {
		t.Errorf("Misses = %v, want 1", stats.Misses)
	}

	if stats.TotalTokens != 100 {
		t.Errorf("TotalTokens = %v, want 100", stats.TotalTokens)
	}

	hitRate := stats.HitRate()
	if hitRate != 0.5 {
		t.Errorf("HitRate = %v, want 0.5", hitRate)
	}
}

func TestMemoryCache_Clear(t *testing.T) {
	cache := NewMemoryCache(1*time.Hour, 100)

	// Add entries
	for i := 0; i < 5; i++ {
		key := &CacheKey{
			Hash: string(rune('a' + i)),
		}
		entry := &CacheEntry{
			Response: &provider.CompletionResponse{ID: string(rune('a' + i))},
		}
		cache.Set(t.Context(), key, entry)
	}

	// Clear
	err := cache.Clear(t.Context())
	if err != nil {
		t.Fatalf("Clear() error = %v", err)
	}

	// Check stats
	stats := cache.Stats()
	if stats.Hits != 0 || stats.Misses != 0 {
		t.Error("Stats should be reset after Clear()")
	}

	// Check entries
	key := &CacheKey{Hash: "a"}
	_, err = cache.Get(t.Context(), key)
	if err == nil {
		t.Error("Get() should fail after Clear()")
	}
}

func TestBuildCacheKey(t *testing.T) {
	req := &provider.CompletionRequest{
		Model: "claude-3-opus",
		Messages: []provider.Message{
			provider.NewTextMessage(provider.RoleSystem, "You are a helpful assistant"),
			provider.NewTextMessage(provider.RoleUser, "Hello world"),
		},
		Temperature: 0.7,
		MaxTokens:   100,
	}

	key := BuildCacheKey(req)

	if key.Model != "claude-3-opus" {
		t.Errorf("Model = %v, want claude-3-opus", key.Model)
	}

	if key.System == "" {
		t.Error("System should not be empty")
	}

	if key.Prompt == "" {
		t.Error("Prompt should not be empty")
	}

	if key.Hash == "" {
		t.Error("Hash should not be empty")
	}
}

func TestBuildCacheKey_Consistency(t *testing.T) {
	req1 := &provider.CompletionRequest{
		Model: "claude-3-opus",
		Messages: []provider.Message{
			provider.NewTextMessage(provider.RoleUser, "Hello world"),
		},
	}

	req2 := &provider.CompletionRequest{
		Model: "claude-3-opus",
		Messages: []provider.Message{
			provider.NewTextMessage(provider.RoleUser, "Hello world"),
		},
	}

	key1 := BuildCacheKey(req1)
	key2 := BuildCacheKey(req2)

	if key1.Hash != key2.Hash {
		t.Error("Same requests should produce same hash")
	}
}

func TestNormalizePrompt(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "trim spaces",
			input:    "  hello world  ",
			expected: "hello world",
		},
		{
			name:     "multiple spaces",
			input:    "hello    world",
			expected: "hello world",
		},
		{
			name:     "newlines",
			input:    "hello\n\nworld",
			expected: "hello world",
		},
		{
			name:     "tabs",
			input:    "hello\t\tworld",
			expected: "hello world",
		},
		{
			name:     "unicode whitespace and case",
			input:    "\u00a0Hello\u2003世界\u3000",
			expected: "Hello 世界",
		},
		{
			name:     "only whitespace",
			input:    "\t\n\u2003",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := NormalizePrompt(tt.input)
			if result != tt.expected {
				t.Errorf("NormalizePrompt() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestCachingProvider(t *testing.T) {
	// Create mock provider
	mockProvider := &mockProvider{
		callCount: 0,
	}

	cache := NewMemoryCache(1*time.Hour, 100)
	cachingProvider := NewCachingProvider(mockProvider, cache)

	req := &provider.CompletionRequest{
		Model: "test-model",
		Messages: []provider.Message{
			provider.NewTextMessage(provider.RoleUser, "test"),
		},
	}

	// First call - cache miss
	resp1, err := cachingProvider.Complete(t.Context(), req)
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	if mockProvider.callCount != 1 {
		t.Errorf("Provider should be called once, got %d", mockProvider.callCount)
	}

	// Second call - cache hit
	resp2, err := cachingProvider.Complete(t.Context(), req)
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	if mockProvider.callCount != 1 {
		t.Errorf("Provider should not be called again (cache hit), got %d calls", mockProvider.callCount)
	}

	// Responses should match
	if resp1.ID != resp2.ID {
		t.Error("Cached response should match original")
	}
}

func TestCachingProvider_Name(t *testing.T) {
	mockProvider := &mockProvider{}
	cache := NewMemoryCache(1*time.Hour, 100)
	cachingProvider := NewCachingProvider(mockProvider, cache)

	if cachingProvider.Name() != "mock" {
		t.Errorf("Name() = %v, want mock", cachingProvider.Name())
	}
}

// Mock provider for testing
type mockProvider struct {
	callCount int
}

func (m *mockProvider) Name() string {
	return "mock"
}

func (m *mockProvider) Complete(ctx context.Context, req *provider.CompletionRequest) (*provider.CompletionResponse, error) {
	m.callCount++
	return &provider.CompletionResponse{
		ID:    "resp-1",
		Model: req.Model,
		Content: []provider.ContentBlock{
			{Type: provider.ContentTypeText, Text: "mock response"},
		},
		Usage: tokenizer.TokenUsage{TotalTokens: 50},
	}, nil
}

func (m *mockProvider) CompleteStream(ctx context.Context, req *provider.CompletionRequest) (*provider.StreamReader, error) {
	return nil, nil
}

func (m *mockProvider) ListModels(ctx context.Context) ([]provider.Model, error) {
	return []provider.Model{}, nil
}

func (m *mockProvider) GetModel(ctx context.Context, modelID string) (*provider.Model, error) {
	return &provider.Model{ID: modelID}, nil
}

func (m *mockProvider) CountTokens(text string) (int, error) {
	return len(text) / 4, nil
}

func TestMemoryCacheInvalidateByModelPreservesOtherModels(t *testing.T) {
	cache := NewMemoryCache(time.Hour, 5)
	target := &CacheKey{Model: "target", Hash: "target"}
	other := &CacheKey{Model: "other", Hash: "other"}
	empty := &CacheKey{Hash: "empty"}
	replacement := &CacheKey{Model: "other", Hash: "shared"}

	keys := []*CacheKey{target, other, empty, {Model: "target", Hash: "shared"}, replacement}
	for _, key := range keys {
		if err := cache.Set(t.Context(), key, &CacheEntry{}); err != nil {
			t.Fatal(err)
		}
	}

	if got := cache.InvalidateByModel(target.Model); got != 1 {
		t.Errorf("removed %d target entries, want 1", got)
	}
	if _, err := cache.Get(t.Context(), target); err == nil {
		t.Error("target entry remained in cache")
	}
	if got := cache.InvalidateByModel("unknown"); got != 0 {
		t.Errorf("removed %d entries for an unknown model, want 0", got)
	}
	if got := cache.InvalidateByModel(""); got != 1 {
		t.Errorf("removed %d entries for the empty model, want 1", got)
	}
	for _, key := range []*CacheKey{other, replacement} {
		if _, err := cache.Get(t.Context(), key); err != nil {
			t.Errorf("lookup for %q: %v", key.Hash, err)
		}
	}
}

func TestMemoryCacheDeleteReleasesCapacity(t *testing.T) {
	c := NewMemoryCache(time.Hour, 2)
	ctx := t.Context()
	removed, kept, newKey := &CacheKey{Hash: "removed"}, &CacheKey{Hash: "kept"}, &CacheKey{Hash: "new"}
	for _, key := range []*CacheKey{removed, kept} {
		if err := c.Set(ctx, key, &CacheEntry{}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := c.Delete(ctx, removed); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Get(ctx, removed); err == nil {
		t.Error("deleted entry still exists")
	}
	if err := c.Set(ctx, newKey, &CacheEntry{}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []*CacheKey{kept, newKey} {
		if _, err := c.Get(ctx, key); err != nil {
			t.Errorf("Get(%s) = %v", key.Hash, err)
		}
	}
	if got := c.Stats().Evictions; got != 0 {
		t.Errorf("evictions = %d", got)
	}
}

type streamTestProvider struct {
	provider.Provider
	stream func(context.Context, *provider.CompletionRequest) (*provider.StreamReader, error)
}

func (p streamTestProvider) CompleteStream(ctx context.Context, req *provider.CompletionRequest) (*provider.StreamReader, error) {
	return p.stream(ctx, req)
}

func TestCachingProviderStreamBypassesCache(t *testing.T) {
	ctx := t.Context()
	request := &provider.CompletionRequest{Model: "fixture"}
	sentinel := errors.New("stream unavailable")
	reader := new(provider.StreamReader)
	calls := 0
	upstream := streamTestProvider{stream: func(gotCtx context.Context, gotReq *provider.CompletionRequest) (*provider.StreamReader, error) {
		calls++
		if gotCtx != ctx || gotReq != request {
			t.Error("stream inputs changed")
		}
		if calls == 1 {
			return reader, nil
		}
		return nil, sentinel
	}}
	// Any access to this cache fails immediately.
	wrapped := NewCachingProvider(upstream, struct{ Cache }{})
	if got, err := wrapped.CompleteStream(ctx, request); got != reader || err != nil {
		t.Errorf("first stream = %p, %v", got, err)
	}
	if got, err := wrapped.CompleteStream(ctx, request); got != nil || !errors.Is(err, sentinel) {
		t.Errorf("second stream = %p, %v", got, err)
	}
	if calls != 2 {
		t.Errorf("provider calls = %d, want 2", calls)
	}
}

func TestCachingProviderSeparatesCompletionSemantics(t *testing.T) {
	ctx := t.Context()
	base := provider.CompletionRequest{
		Model: "fixture", TopP: 0.25, Temperature: 0.2, System: "original",
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "fixture"}},
	}
	for _, tc := range []struct {
		name   string
		change func(*provider.CompletionRequest)
	}{
		{"top p", func(r *provider.CompletionRequest) { r.TopP = 0.75 }},
		{"top k", func(r *provider.CompletionRequest) { r.TopK = 30 }},
		{"temperature precision", func(r *provider.CompletionRequest) { r.Temperature = 0.20000001 }},
		{"role", func(r *provider.CompletionRequest) {
			r.Messages = []provider.Message{{Role: provider.RoleAssistant, Content: "fixture"}}
		}},
		{"message order", func(r *provider.CompletionRequest) {
			r.Messages = []provider.Message{
				{Role: provider.RoleSystem, Content: "instructions"}, {Role: provider.RoleUser, Content: "fixture"},
			}
		}},
		{"content blocks", func(r *provider.CompletionRequest) {
			r.Messages = []provider.Message{{Role: provider.RoleUser,
				Content: []provider.ContentBlock{{Type: provider.ContentTypeText, Text: "fixture"}, {Type: provider.ContentTypeText, Text: "second block"}},
			}}
		}},
		{"system", func(r *provider.CompletionRequest) { r.System = "changed" }},
		{"stops", func(r *provider.CompletionRequest) { r.StopSequences = []string{"end"} }},
		{"tool choice", func(r *provider.CompletionRequest) { r.ToolChoice = provider.ToolChoice{Type: "none"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := &mockProvider{}
			p := NewCachingProvider(upstream, NewMemoryCache(time.Hour, 4))
			changed := base
			tc.change(&changed)
			same := base
			same.Metadata = map[string]string{"trace": "another"}
			for _, req := range []*provider.CompletionRequest{&base, &same, &changed, &changed} {
				if _, err := p.Complete(t.Context(), req); err != nil {
					t.Fatal(err)
				}
			}
			if upstream.callCount != 2 {
				t.Errorf("upstream calls=%d, want 2", upstream.callCount)
			}
		})
	}

	upstream := &mockProvider{}
	p := NewCachingProvider(upstream, struct{ Cache }{})
	unencodable := base
	unencodable.Tools = []provider.Tool{{Function: provider.FunctionDef{Parameters: map[string]any{"unsupported": make(chan int)}}}}
	for range 2 {
		if _, err := p.Complete(ctx, &unencodable); err != nil {
			t.Fatal(err)
		}
	}
	if upstream.callCount != 2 || BuildCacheKey(&unencodable).Hash != "" {
		t.Errorf("unencodable request did not bypass cache, upstream calls=%d", upstream.callCount)
	}
}

func TestMemoryCacheOwnsCompletionPayload(t *testing.T) {
	ctx := t.Context()
	c := NewMemoryCache(time.Hour, 2)
	key := &CacheKey{Hash: "fixture"}
	metadata := map[string]any{"list": []any{int64(123), []byte("original")}}
	metadata["self"] = metadata
	entry := &CacheEntry{Response: &provider.CompletionResponse{Metadata: metadata, Content: []provider.ContentBlock{{
		ToolUse:    &provider.ToolUse{Name: "original", Input: map[string]any{"nested": map[string]any{"text": "original"}}},
		ToolResult: &provider.ToolResult{Content: "original"},
		Image:      &provider.Image{Data: "original"},
	}}}}
	mutate := func(resp *provider.CompletionResponse) {
		block := resp.Content[0]
		block.ToolUse.Name = "changed"
		block.ToolUse.Input["nested"].(map[string]any)["text"] = "changed"
		block.ToolResult.Content = "changed"
		block.Image.Data = "changed"
		list := resp.Metadata["self"].(map[string]any)["list"].([]any)
		list[0] = int64(0)
		list[1].([]byte)[0] = 'x'
	}
	if err := c.Set(ctx, key, entry); err != nil {
		t.Fatal(err)
	}
	mutate(entry.Response)
	for range 2 {
		got, err := c.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		block := got.Response.Content[0]
		list := got.Response.Metadata["list"].([]any)
		if block.ToolUse.Name != "original" || block.ToolUse.Input["nested"].(map[string]any)["text"] != "original" ||
			block.ToolResult.Content != "original" || block.Image.Data != "original" || list[0] != int64(123) || string(list[1].([]byte)) != "original" {
			t.Error("cache snapshot was changed through caller-owned data")
		}
		mutate(got.Response)
	}
	empty := &CacheEntry{Response: &provider.CompletionResponse{}}
	if err := c.Set(ctx, key, empty); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx, key)
	if err != nil || got.Response.Content != nil || got.Response.Metadata != nil {
		t.Errorf("nil fields not preserved: %+v, %v", got, err)
	}
}

func BenchmarkBuildCacheKey(b *testing.B) {
	request := &provider.CompletionRequest{Model: "fixture", System: "instructions", Temperature: 0.2, TopP: 0.75,
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "ordinary completion request"}},
		Tools:    []provider.Tool{{Type: "function", Function: provider.FunctionDef{Name: "lookup", Parameters: map[string]any{"type": "object"}}}},
	}
	b.ReportAllocs()
	for b.Loop() {
		BuildCacheKey(request)
	}
}

type metadataTestProvider struct {
	mockProvider
	listModels  func(context.Context) ([]provider.Model, error)
	getModel    func(context.Context, string) (*provider.Model, error)
	countTokens func(string) (int, error)
}

func (p *metadataTestProvider) ListModels(ctx context.Context) ([]provider.Model, error) {
	return p.listModels(ctx)
}

func (p *metadataTestProvider) GetModel(ctx context.Context, id string) (*provider.Model, error) {
	return p.getModel(ctx, id)
}

func (p *metadataTestProvider) CountTokens(text string) (int, error) {
	return p.countTokens(text)
}

func TestCachedProviderDelegatesMetadata(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		name := "success"
		var wantErr error
		if unavailable {
			name = "failure"
			wantErr = errors.New("model metadata unavailable")
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			model := &provider.Model{ID: "fixture"}
			var lists, gets, counts int
			upstream := &metadataTestProvider{
				listModels: func(got context.Context) ([]provider.Model, error) {
					lists++
					if got != ctx {
						t.Error("ListModels lost the caller context")
					}
					return []provider.Model{*model}, wantErr
				},
				getModel: func(got context.Context, id string) (*provider.Model, error) {
					gets++
					if got != ctx || id != model.ID {
						t.Errorf("GetModel: context match=%t, id=%q", got == ctx, id)
					}
					return model, wantErr
				},
				countTokens: func(text string) (int, error) {
					counts++
					if text != "token fixture" {
						t.Errorf("CountTokens text = %q", text)
					}
					return 7, wantErr
				},
			}
			cache := NewMemoryCache(time.Hour, 1)
			p := NewCachingProvider(upstream, cache)
			if got, err := p.ListModels(ctx); len(got) != 1 || got[0].ID != model.ID || !errors.Is(err, wantErr) {
				t.Errorf("ListModels = %v, %v", got, err)
			}
			if got, err := p.GetModel(ctx, model.ID); got != model || !errors.Is(err, wantErr) {
				t.Errorf("GetModel = %v, %v", got, err)
			}
			if got, err := p.CountTokens("token fixture"); got != 7 || !errors.Is(err, wantErr) {
				t.Errorf("CountTokens = %d, %v", got, err)
			}
			if lists != 1 || gets != 1 || counts != 1 || cache.Stats() != (CacheStats{}) {
				t.Errorf("calls = %d/%d/%d, stats = %+v", lists, gets, counts, cache.Stats())
			}
		})
	}
}
