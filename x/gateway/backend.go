package gateway

import (
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
)

const (
	backendHealthy uint32 = 1 << iota
	backendActiveProbeFailed
)

// Backend represents a backend server
type Backend struct {
	// URL is the backend URL (e.g., "http://localhost:8080")
	URL string

	// ParsedURL is the parsed URL
	ParsedURL *url.URL

	// Weight is the backend weight for load balancing
	// Higher weight = more traffic
	// Default: 1
	Weight int

	// Metadata contains additional backend information
	Metadata map[string]string

	// Health status
	health        atomic.Uint32
	probeSequence atomic.Uint64
	probeMu       sync.Mutex
	appliedProbe  uint64 // Guarded by probeMu.

	// Failure tracking
	consecutiveFailures atomic.Uint32
	totalRequests       atomic.Uint64
	totalFailures       atomic.Uint64
	totalSuccesses      atomic.Uint64

	// Circuit breaker (optional)
	breakerMu      sync.RWMutex
	circuitBreaker CircuitBreaker
}

// NewBackend creates a new backend
func NewBackend(urlStr string) (*Backend, error) {
	parsedURL, err := parseBackendTarget(urlStr)
	if err != nil {
		return nil, err
	}

	return newBackend(urlStr, parsedURL), nil
}

// Do not expose the input URL or its credentials through parse errors.
func parseBackendTarget(target string) (*url.URL, error) {
	parsed, err := url.Parse(target)
	if err != nil || parsed.Hostname() == "" {
		return nil, ErrInvalidConfig
	}
	switch parsed.Scheme {
	case "http", "https", "ws", "wss":
		return parsed, nil
	default:
		return nil, ErrInvalidConfig
	}
}

func newBackend(urlStr string, parsedURL *url.URL) *Backend {
	backend := &Backend{
		URL:       urlStr,
		ParsedURL: parsedURL,
		Weight:    1,
		Metadata:  make(map[string]string),
	}

	// Mark as healthy by default
	backend.health.Store(backendHealthy)

	return backend
}

// IsHealthy returns whether the backend is healthy
func (b *Backend) IsHealthy() bool {
	return b.health.Load() == backendHealthy
}

// SetHealthy also clears the active probe failure when marking a backend healthy.
func (b *Backend) SetHealthy(healthy bool) {
	if healthy {
		b.consecutiveFailures.Store(0)
		b.health.Store(backendHealthy)
		return
	}
	b.health.And(^backendHealthy)
}

// SetCircuitBreaker sets the circuit breaker for this backend
func (b *Backend) SetCircuitBreaker(cb CircuitBreaker) {
	b.breakerMu.Lock()
	b.circuitBreaker = cb
	b.breakerMu.Unlock()
}

// HasCircuitBreaker returns whether this backend has a circuit breaker
func (b *Backend) HasCircuitBreaker() bool {
	return b.breaker() != nil
}

func (b *Backend) breaker() CircuitBreaker {
	b.breakerMu.RLock()
	defer b.breakerMu.RUnlock()
	return b.circuitBreaker
}

// Execute executes a function with circuit breaker protection
// If no circuit breaker is set, executes directly
func (b *Backend) Execute(fn func() error) error {
	cb := b.breaker()
	if cb == nil {
		return fn()
	}

	return cb.Call(fn)
}

// RecordSuccess records a successful request
func (b *Backend) RecordSuccess() {
	b.totalRequests.Add(1)
	b.totalSuccesses.Add(1)
	b.consecutiveFailures.Store(0)

	// An in-flight success clears passive failures only.
	b.health.Or(backendHealthy)
}

// RecordFailure records a failed request
func (b *Backend) RecordFailure(threshold uint32) {
	b.totalRequests.Add(1)
	b.totalFailures.Add(1)

	failures := b.consecutiveFailures.Add(1)

	// Mark as unhealthy if threshold exceeded
	if failures >= threshold {
		b.SetHealthy(false)
	}
}

// Stats returns backend statistics
func (b *Backend) Stats() BackendStats {
	return BackendStats{
		URL:                 b.URL,
		Healthy:             b.IsHealthy(),
		Weight:              b.Weight,
		TotalRequests:       b.totalRequests.Load(),
		TotalFailures:       b.totalFailures.Load(),
		TotalSuccesses:      b.totalSuccesses.Load(),
		ConsecutiveFailures: b.consecutiveFailures.Load(),
	}
}

// BackendStats holds backend statistics
type BackendStats struct {
	URL                 string
	Healthy             bool
	Weight              int
	TotalRequests       uint64
	TotalFailures       uint64
	TotalSuccesses      uint64
	ConsecutiveFailures uint32
}

// BackendPool manages a pool of backends
type BackendPool struct {
	backends []*Backend
	mu       sync.RWMutex
}

// NewBackendPool creates a new backend pool
func NewBackendPool(urls []string) (*BackendPool, error) {
	backends := make([]*Backend, 0, len(urls))

	for _, urlStr := range urls {
		backend, err := NewBackend(urlStr)
		if err != nil {
			return nil, err
		}
		backends = append(backends, backend)
	}

	return &BackendPool{
		backends: backends,
	}, nil
}

// Backends returns all backends
func (p *BackendPool) Backends() []*Backend {
	p.mu.RLock()
	defer p.mu.RUnlock()

	result := make([]*Backend, len(p.backends))
	copy(result, p.backends)

	return result
}

// HealthyBackends returns only healthy backends
func (p *BackendPool) HealthyBackends() []*Backend {
	return p.healthyBackendsInto([]*Backend{})
}

func (p *BackendPool) healthyBackendsInto(result []*Backend) []*Backend {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if cap(result) < len(p.backends) {
		result = make([]*Backend, 0, len(p.backends))
	}
	for _, backend := range p.backends {
		if backend.IsHealthy() {
			result = append(result, backend)
		}
	}

	return result
}

// Count returns the total number of backends
func (p *BackendPool) Count() int {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return len(p.backends)
}

// HealthyCount returns the number of healthy backends
func (p *BackendPool) HealthyCount() int {
	p.mu.RLock()
	defer p.mu.RUnlock()

	count := 0
	for _, backend := range p.backends {
		if backend.IsHealthy() {
			count++
		}
	}

	return count
}

// AddBackend adds a backend to the pool
func (p *BackendPool) AddBackend(backend *Backend) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.backends = append(p.backends, backend)
}

// RemoveBackend removes a backend from the pool
func (p *BackendPool) RemoveBackend(url string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	for i, backend := range p.backends {
		if backend.URL == url {
			p.backends = slices.Delete(p.backends, i, i+1)
			return true
		}
	}

	return false
}

// UpdateBackends updates the pool with new backends
func (p *BackendPool) UpdateBackends(urls []string) error {
	newBackends := make([]*Backend, 0, len(urls))

	for _, urlStr := range urls {
		backend, err := NewBackend(urlStr)
		if err != nil {
			return err
		}
		newBackends = append(newBackends, backend)
	}

	p.replaceBackends(newBackends)
	return nil
}

func (p *BackendPool) replaceBackends(backends []*Backend) {
	p.mu.Lock()
	p.backends = backends
	p.mu.Unlock()
}

// GetBackend returns a backend by URL
func (p *BackendPool) GetBackend(url string) *Backend {
	p.mu.RLock()
	defer p.mu.RUnlock()

	for _, backend := range p.backends {
		if backend.URL == url {
			return backend
		}
	}

	return nil
}

// Stats returns statistics for all backends
func (p *BackendPool) Stats() []BackendStats {
	p.mu.RLock()
	defer p.mu.RUnlock()

	stats := make([]BackendStats, len(p.backends))
	for i, backend := range p.backends {
		stats[i] = backend.Stats()
	}

	return stats
}
