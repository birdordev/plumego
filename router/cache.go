package router

import (
	"context"
	"hash/maphash"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/birdordev/plumego/contract"
)

type matchCacheKey struct {
	method, path string
	escaped      bool
}

// matchCache is a read-optimized route-match cache backed by a ring buffer
// for O(1) FIFO eviction. Reads never promote entries. A small
// direct-mapped index lets frequent hits avoid the shared reader counter.
// Set acquires a full Lock and evicts the oldest-inserted entry when full.
type matchCache struct {
	capacity  int
	mu        sync.RWMutex
	data      map[matchCacheKey]*matchResult
	ring      []matchCacheKey // circular FIFO insertion-order buffer
	head      int             // index of the oldest entry
	size      int             // number of live entries
	admission atomic.Pointer[admissionFilter]
	seed      maphash.Seed
	front     [64]atomic.Pointer[matchResult]
	occupancy [256]atomic.Uint64
}

// The front index and occupancy counts use the same hash. An empty
// bucket proves absence even when a different key occupies the front slot.
func (rc *matchCache) bucket(key matchCacheKey) uint8 {
	if rc.capacity == 1 {
		return 0
	}
	return uint8(maphash.String(rc.seed, key.path))
}

type admissionFilter struct {
	slots [128]atomic.Uint64
	seed  maphash.Seed
}

// newMatchCache creates a new route cache with the given capacity.
func newMatchCache(capacity int) *matchCache {
	if capacity <= 0 {
		capacity = defaultCacheCapacity
	}
	return &matchCache{
		capacity: capacity,
		seed:     maphash.MakeSeed(),
		data:     make(map[matchCacheKey]*matchResult, capacity),
		ring:     make([]matchCacheKey, capacity),
	}
}

// Get retrieves a cached route match result without changing
// the FIFO order.
func (rc *matchCache) Get(key matchCacheKey) (*matchResult, bool) {
	bucket := rc.bucket(key)
	if hit := rc.front[bucket%64].Load(); hit != nil && hit.key == key {
		return hit, true
	}
	if rc.occupancy[bucket].Load() == 0 {
		return nil, false
	}
	rc.mu.RLock()
	v, ok := rc.data[key]
	rc.mu.RUnlock()
	return v, ok
}

// Set takes ownership of an unpublished result. When the cache is full the
// oldest-inserted entry is evicted (FIFO).
func (rc *matchCache) Set(key matchCacheKey, value *matchResult) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.setLocked(key, value)
}

// storeMatch uses bounded repeated-use admission for dynamic paths under pressure.
func (rc *matchCache) storeMatch(key matchCacheKey, value *matchResult, dynamic bool) {
	// Rejected scans never acquire the FIFO write lock. Clear replaces the
	// filter, so a concurrent observation cannot repopulate the next generation.
	filter := rc.admission.Load()
	if dynamic && filter != nil {
		hash := (maphash.String(filter.seed, key.path) ^ maphash.String(filter.seed, key.method)) | 1<<63
		slot := &filter.slots[hash%uint64(len(filter.slots))]
		if slot.Swap(hash) != hash {
			return
		}
		// Admission is optional. A contended writer already has a valid
		// request-local match and need not queue behind readers or writers.
		if !rc.mu.TryLock() {
			return
		}
		slot.CompareAndSwap(hash, 0)
	} else {
		rc.mu.Lock()
	}
	defer rc.mu.Unlock()
	if _, exists := rc.data[key]; exists {
		return
	}
	if dynamic && rc.admission.Load() != filter {
		return
	}

	// HTTP methods and path segments can both alias an entire request line.
	// Detach only admitted, unpublished matches before handing them to readers.
	switch key.method {
	case http.MethodGet:
		key.method = http.MethodGet
	case http.MethodHead:
		key.method = http.MethodHead
	default:
		key.method = strings.Clone(key.method)
	}

	key.path = strings.Clone(key.path)
	if len(value.paramKeys) > 0 {
		ctx := contract.WithRouteState(context.Background(), &value.routeState)
		var owned contract.RouteState
		owned.SetPattern(value.RoutePattern)
		owned.SetName(value.RouteName)
		for _, name := range value.paramKeys {
			owned.AddParam(name, strings.Clone(contract.RequestParamFromContext(ctx, name)))
		}
		value.routeState = owned
	}
	rc.setLocked(key, value)
}

func (rc *matchCache) setLocked(key matchCacheKey, value *matchResult) {
	bucket := rc.bucket(key)
	if _, exists := rc.data[key]; !exists {
		if rc.size == rc.capacity {
			oldest := rc.ring[rc.head]
			oldBucket := rc.bucket(oldest)
			slot := &rc.front[oldBucket%64]
			if hit := slot.Load(); hit != nil && hit.key == oldest {
				slot.Store(nil)
			}
			delete(rc.data, oldest)
			rc.occupancy[oldBucket].Add(^uint64(0))
			rc.ring[rc.head] = key
			rc.head = (rc.head + 1) % rc.capacity
		} else {
			rc.ring[(rc.head+rc.size)%rc.capacity] = key
			rc.size++
			if rc.size == rc.capacity {
				rc.admission.Store(&admissionFilter{seed: maphash.MakeSeed()})
			}
		}
		rc.occupancy[bucket].Add(1)
	}
	value.key = key
	rc.data[key] = value
	rc.front[bucket%64].Store(value)
}

// Clear removes all entries from the cache.
func (rc *matchCache) Clear() {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.size == 0 {
		return
	}
	for i := range rc.front {
		if rc.front[i].Load() != nil {
			rc.front[i].Store(nil)
		}
	}
	for i := 0; i < rc.size; i++ {
		rc.occupancy[rc.bucket(rc.ring[i])].Store(0)
	}
	clear(rc.data)
	clear(rc.ring)
	rc.admission.Store(nil)
	rc.head = 0
	rc.size = 0
}
