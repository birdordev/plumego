package router

import (
	"fmt"
	"sync"
	"testing"
)

func TestMatcherCacheConcurrentAccess(t *testing.T) {
	cache := newMatchCache(64)
	for i := 0; i < 64; i++ {
		cache.Set(matchCacheKey{path: fmt.Sprintf("key-%d", i)}, &matchResult{})
	}

	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				key := fmt.Sprintf("key-%d", (id+j)%128)
				cache.Get(matchCacheKey{path: key})
			}
		}(i)
	}

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				key := fmt.Sprintf("key-%d", (id*500+j)%128)
				cache.Set(matchCacheKey{path: key}, &matchResult{})
			}
		}(i)
	}

	wg.Wait()

	if count := matchCacheEntryCount(cache); count > 64 {
		t.Fatalf("cache entry count exceeded capacity: %d", count)
	}
}

func TestCacheIndexTracksFIFOAndCollisions(t *testing.T) {
	c := newMatchCache(2)
	get := matchCacheKey{method: "GET", path: "/shared"}
	post := matchCacheKey{method: "POST", path: get.path}
	escaped := matchCacheKey{method: "POST", path: get.path, escaped: true}
	a, b, replacement := new(matchResult), new(matchResult), new(matchResult)
	check := func(key matchCacheKey, want *matchResult) {
		t.Helper()
		if got, ok := c.Get(key); ok != (want != nil) || got != want {
			t.Fatalf("key %+v got %p,%t want %p", key, got, ok, want)
		}
	}
	c.Set(get, a)
	c.Set(post, b)
	check(get, a)
	check(escaped, nil)
	c.Set(get, replacement)
	check(get, replacement)
	other := new(matchResult)
	c.Set(escaped, other)
	check(get, nil)
	check(post, b)
	check(escaped, other)
	c.Clear()
	check(post, nil)
	check(escaped, nil)
}

func TestCacheIndexDropsEvictedMatch(t *testing.T) {
	cache := newMatchCache(1)
	a := matchCacheKey{method: "GET", path: "/a"}
	b := matchCacheKey{method: "GET", path: "/b"}
	cache.Set(a, new(matchResult))
	cache.Set(b, new(matchResult))
	if _, ok := cache.Get(a); ok {
		t.Fatal("evicted match remained visible")
	}
}

func TestCacheIndexPublicationDoesNotAllocate(t *testing.T) {
	cache := newMatchCache(1)
	keys := [2]matchCacheKey{{method: "GET", path: "/one"}, {method: "GET", path: "/two"}}
	values := make([]matchResult, 101)
	cache.Set(keys[1], new(matchResult))
	i := 0
	if n := testing.AllocsPerRun(100, func() {
		cache.Set(keys[i%2], &values[i])
		i++
	}); n != 0 {
		t.Fatalf("index allocated %g times per publication", n)
	}
}
