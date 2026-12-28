package distributed

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/birdordev/plumego/store/cache"
)

// ReplicationMode defines how data is replicated across nodes
type ReplicationMode int

const (
	// ReplicationNone means no replication (single copy)
	ReplicationNone ReplicationMode = iota

	// ReplicationAsync means asynchronous replication (fast writes, eventual consistency)
	ReplicationAsync

	// ReplicationSync means synchronous best-effort replica writes. It waits for
	// selected replicas and reports failures, but it does not roll back replicas
	// that accepted the mutation before another replica failed.
	ReplicationSync
)

// FailoverStrategy defines how to handle node failures
type FailoverStrategy int

const (
	// FailoverNextNode tries the next node in the hash ring
	FailoverNextNode FailoverStrategy = iota

	// FailoverAllNodes broadcasts to all healthy nodes
	FailoverAllNodes

	// FailoverRetry retries the same node with backoff
	FailoverRetry
)

const (
	failoverRetryAttempts                 = 3
	failoverRetryBackoff                  = 10 * time.Millisecond
	defaultAsyncTimeout                   = 2 * time.Second
	defaultAsyncReplicationMaxConcurrency = 64
	defaultAsyncReplicationQueueSize      = 256
)

// ErrClosed is returned when operations are attempted after the cache is closed.
var ErrClosed = fmt.Errorf("distributed: %w", cache.ErrCacheClosed)

// AsyncReplicationDropReason identifies why async secondary replication work was dropped.
type AsyncReplicationDropReason string

const (
	// AsyncReplicationDropQueueFull means the bounded async replication queue had no capacity.
	AsyncReplicationDropQueueFull AsyncReplicationDropReason = "queue_full"

	// AsyncReplicationDropClosed means the cache was closed before async replication could be scheduled.
	AsyncReplicationDropClosed AsyncReplicationDropReason = "closed"
)

// AsyncReplicationDrop describes an async secondary replication attempt that was not scheduled.
type AsyncReplicationDrop struct {
	Operation string
	Key       string
	NodeID    string
	Reason    AsyncReplicationDropReason
}

// DistributedCache implements a distributed cache using consistent hashing
type DistributedCache struct {
	ring              HashRing
	healthChecker     *HealthChecker
	replicationMode   ReplicationMode
	replicationFactor int
	failoverStrategy  FailoverStrategy
	failoverAttempts  int
	failoverBackoff   time.Duration
	asyncTimeout      time.Duration
	asyncConcurrency  int
	syncConcurrency   int
	asyncQueue        chan asyncReplicationJob
	asyncDropHandler  func(AsyncReplicationDrop)
	lifetime          context.Context
	cancel            context.CancelFunc
	active            sync.WaitGroup
	asyncWG           sync.WaitGroup
	closed            atomic.Bool
	metrics           *DistributedMetrics
	mu                sync.RWMutex
	closeOnce         sync.Once
}

// Config configures the distributed cache
type Config struct {
	VirtualNodes                   int
	ReplicationFactor              int
	ReplicationMode                ReplicationMode
	FailoverStrategy               FailoverStrategy
	HashFunc                       HashFunc
	HealthCheckInterval            time.Duration
	HealthCheckTimeout             time.Duration
	HealthProbe                    HealthProbe
	FailoverRetryAttempts          int
	FailoverRetryBackoff           time.Duration
	AsyncReplicationTimeout        time.Duration
	AsyncReplicationMaxConcurrency int
	SyncReplicationMaxConcurrency  int
	AsyncReplicationQueueSize      int
	AsyncReplicationDropHandler    func(AsyncReplicationDrop)
	EnableMetrics                  bool
}

// DefaultConfig returns the default distributed cache configuration
func DefaultConfig() *Config {
	return &Config{
		VirtualNodes:                   150,
		ReplicationFactor:              1,
		ReplicationMode:                ReplicationAsync,
		FailoverStrategy:               FailoverNextNode,
		HashFunc:                       nil, // Will use default FNV-1a
		HealthCheckInterval:            10 * time.Second,
		HealthCheckTimeout:             2 * time.Second,
		FailoverRetryAttempts:          failoverRetryAttempts,
		FailoverRetryBackoff:           failoverRetryBackoff,
		AsyncReplicationTimeout:        defaultAsyncTimeout,
		AsyncReplicationMaxConcurrency: defaultAsyncReplicationMaxConcurrency,
		AsyncReplicationQueueSize:      defaultAsyncReplicationQueueSize,
		EnableMetrics:                  true,
	}
}

// Validate checks whether the distributed cache configuration is usable.
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	if c.VirtualNodes > maxVirtualNodePlacementsPerNode {
		return fmt.Errorf("%w: %w", cache.ErrInvalidConfig, ErrHashRingNodeTooLarge)
	}
	if c.AsyncReplicationMaxConcurrency > 4096 || c.AsyncReplicationQueueSize > 1<<20 {
		return fmt.Errorf("%w: distributed: async replication exceeds worker or queue limit", cache.ErrInvalidConfig)
	}
	if c.VirtualNodes < 0 {
		return fmt.Errorf("%w: distributed: virtual nodes cannot be negative", cache.ErrInvalidConfig)
	}
	if c.ReplicationFactor <= 0 {
		return fmt.Errorf("%w: distributed: replication factor must be greater than 0", cache.ErrInvalidConfig)
	}
	if c.ReplicationMode < ReplicationNone || c.ReplicationMode > ReplicationSync {
		return fmt.Errorf("%w: distributed: invalid replication mode", cache.ErrInvalidConfig)
	}
	if c.FailoverStrategy < FailoverNextNode || c.FailoverStrategy > FailoverRetry {
		return fmt.Errorf("%w: distributed: invalid failover strategy", cache.ErrInvalidConfig)
	}
	if c.HealthCheckInterval < 0 {
		return fmt.Errorf("%w: distributed: health check interval cannot be negative", cache.ErrInvalidConfig)
	}
	if c.HealthCheckTimeout < 0 {
		return fmt.Errorf("%w: distributed: health check timeout cannot be negative", cache.ErrInvalidConfig)
	}
	if c.FailoverRetryAttempts < 0 {
		return fmt.Errorf("%w: distributed: failover retry attempts cannot be negative", cache.ErrInvalidConfig)
	}
	if c.FailoverRetryBackoff < 0 {
		return fmt.Errorf("%w: distributed: failover retry backoff cannot be negative", cache.ErrInvalidConfig)
	}
	if c.AsyncReplicationTimeout < 0 {
		return fmt.Errorf("%w: distributed: async replication timeout cannot be negative", cache.ErrInvalidConfig)
	}
	if c.AsyncReplicationMaxConcurrency < 0 {
		return fmt.Errorf("%w: distributed: async replication max concurrency cannot be negative", cache.ErrInvalidConfig)
	}
	if c.SyncReplicationMaxConcurrency < 0 {
		return fmt.Errorf("%w: distributed: sync replication max concurrency cannot be negative", cache.ErrInvalidConfig)
	}
	if c.AsyncReplicationQueueSize < 0 {
		return fmt.Errorf("%w: distributed: async replication queue size cannot be negative", cache.ErrInvalidConfig)
	}
	return nil
}

// New creates a new distributed cache.
//
// Prefer NewWithConfig when callers need construction errors. New is retained as
// a compatibility helper and returns nil when validation fails.
func New(nodes []CacheNode, config *Config) *DistributedCache {
	dc, err := NewWithConfig(nodes, config)
	if err != nil {
		return nil
	}
	return dc
}

// NewWithConfig creates a new distributed cache and returns construction errors.
func NewWithConfig(nodes []CacheNode, config *Config) (*DistributedCache, error) {
	if config == nil {
		config = DefaultConfig()
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	defaults := DefaultConfig()
	normalized := *config
	if normalized.VirtualNodes == 0 {
		normalized.VirtualNodes = defaults.VirtualNodes
	}
	if normalized.HealthCheckInterval == 0 {
		normalized.HealthCheckInterval = defaults.HealthCheckInterval
	}
	if normalized.HealthCheckTimeout == 0 {
		normalized.HealthCheckTimeout = defaults.HealthCheckTimeout
	}
	if normalized.FailoverRetryAttempts == 0 {
		normalized.FailoverRetryAttempts = defaults.FailoverRetryAttempts
	}
	if normalized.FailoverRetryBackoff == 0 {
		normalized.FailoverRetryBackoff = defaults.FailoverRetryBackoff
	}
	if normalized.AsyncReplicationTimeout == 0 {
		normalized.AsyncReplicationTimeout = defaults.AsyncReplicationTimeout
	}
	if normalized.AsyncReplicationMaxConcurrency == 0 {
		normalized.AsyncReplicationMaxConcurrency = defaults.AsyncReplicationMaxConcurrency
	}
	if normalized.SyncReplicationMaxConcurrency == 0 {
		normalized.SyncReplicationMaxConcurrency = normalized.AsyncReplicationMaxConcurrency
	}
	if normalized.AsyncReplicationQueueSize == 0 {
		normalized.AsyncReplicationQueueSize = defaults.AsyncReplicationQueueSize
	}

	// Create hash ring
	ringConfig := &ConsistentHashRingConfig{
		VirtualNodes: normalized.VirtualNodes,
		HashFunc:     normalized.HashFunc,
	}
	ring := NewConsistentHashRing(ringConfig)

	// Add nodes to ring
	for _, node := range nodes {
		if err := ring.Add(node); err != nil {
			return nil, fmt.Errorf("%w: %w", cache.ErrInvalidConfig, err)
		}
	}

	// Create health checker
	healthConfig := &HealthCheckerConfig{
		CheckInterval: normalized.HealthCheckInterval,
		CheckTimeout:  normalized.HealthCheckTimeout,
		Probe:         normalized.HealthProbe,
	}
	healthChecker := NewHealthChecker(healthConfig)

	// Add nodes to health checker
	for _, node := range nodes {
		if err := healthChecker.AddNode(node); err != nil {
			healthChecker.Stop()
			return nil, fmt.Errorf("%w: %w", cache.ErrInvalidConfig, err)
		}
	}

	// Start health checking
	healthChecker.Start()

	var metrics *DistributedMetrics
	if normalized.EnableMetrics {
		metrics = &DistributedMetrics{}
	}

	dc := &DistributedCache{
		ring:              ring,
		healthChecker:     healthChecker,
		replicationMode:   normalized.ReplicationMode,
		replicationFactor: normalized.ReplicationFactor,
		failoverStrategy:  normalized.FailoverStrategy,
		failoverAttempts:  normalized.FailoverRetryAttempts,
		failoverBackoff:   normalized.FailoverRetryBackoff,
		asyncTimeout:      normalized.AsyncReplicationTimeout,
		asyncConcurrency:  normalized.AsyncReplicationMaxConcurrency,
		syncConcurrency:   normalized.SyncReplicationMaxConcurrency,
		asyncDropHandler:  normalized.AsyncReplicationDropHandler,
		metrics:           metrics,
	}
	dc.lifetime, dc.cancel = context.WithCancel(context.Background())
	if normalized.ReplicationMode == ReplicationAsync && normalized.ReplicationFactor > 1 {

		dc.asyncQueue = make(chan asyncReplicationJob, normalized.AsyncReplicationQueueSize)
		dc.startAsyncReplicationWorkers(normalized.AsyncReplicationMaxConcurrency)
	}

	return dc, nil
}

// Close cancels and joins foreground operations, probes and replication.
// Nodes are borrowed. Call Close outside node methods and callbacks.
func (dc *DistributedCache) Close() error {
	if dc == nil || dc.healthChecker == nil {
		return nil
	}
	dc.closeOnce.Do(func() {
		dc.mu.Lock()
		dc.closed.Store(true)
		dc.mu.Unlock()
		if dc.cancel != nil {
			dc.cancel()
		}
		dc.healthChecker.Stop()
		dc.active.Wait()
		dc.asyncWG.Wait()
		dc.drainAsyncReplicationQueue()
	})
	return nil
}

// Admission and shutdown share the lock so Wait cannot race with Add.
// Retain caller values and deadlines, and detach the lifetime hook on return.
func (dc *DistributedCache) begin(parent context.Context) (context.Context, func(), error) {
	if dc == nil {
		return nil, nil, ErrClosed
	}
	if parent == nil {
		parent = context.Background()
	}
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	if dc.closed.Load() {
		return nil, nil, ErrClosed
	}
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	stop := context.AfterFunc(dc.lifetime, func() { cancel(ErrClosed) })
	dc.active.Add(1)
	return ctx, func() {
		stop()
		cancel(nil)
		dc.active.Done()
	}, nil
}

// Get retrieves a value from the distributed cache
func (dc *DistributedCache) Get(ctx context.Context, key string) ([]byte, error) {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	// Get primary node
	node, err := dc.ring.Get(key)
	if err != nil {
		return nil, err
	}

	// Try primary node
	if node.IsHealthy() {
		value, err := node.Cache().Get(ctx, key)
		if err == nil {
			return cloneBytes(value), nil
		}

		// If error is not "not found", try failover
		if !errors.Is(err, cache.ErrNotFound) {
			return dc.failoverGet(ctx, key, node.ID(), err)
		}

		return nil, err
	}

	// Primary node unhealthy, try failover
	return dc.failoverGet(ctx, key, node.ID(), ErrNodeUnhealthy)
}

// Set stores a value in the distributed cache
func (dc *DistributedCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	nodes, err := dc.replicationNodes(key)
	if err != nil {
		return err
	}

	switch dc.replicationMode {
	case ReplicationSync:
		return dc.setSyncReplicas(ctx, nodes, key, value, ttl)
	case ReplicationAsync:
		return dc.setAsyncReplicas(ctx, nodes, key, value, ttl)
	default:
		// No replication, just write to primary
		if len(nodes) > 0 && nodes[0].IsHealthy() {
			return nodes[0].Cache().Set(ctx, key, cloneBytes(value), ttl)
		}
		return ErrNodeUnhealthy
	}
}

// Delete removes a value from the distributed cache
func (dc *DistributedCache) Delete(ctx context.Context, key string) error {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	nodes, err := dc.replicationNodes(key)
	if err != nil {
		return err
	}

	// Delete from all replicas. This is best-effort and may leave partial
	// side effects when some replicas accept the delete before another fails.
	var firstErr error
	deleted := 0
	for _, node := range nodes {
		if err := ctx.Err(); err != nil {
			return errors.Join(firstErr, err)
		}
		if !node.IsHealthy() {
			if firstErr == nil {
				firstErr = ErrNodeUnhealthy
			}
			continue
		}

		err := node.Cache().Delete(ctx, key)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if err == nil {
			deleted++
		}
	}

	if deleted == 0 && firstErr != nil {
		return firstErr
	}
	return firstErr
}

// Exists checks if a key exists in the distributed cache
func (dc *DistributedCache) Exists(ctx context.Context, key string) (bool, error) {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return false, err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	// Get primary node
	node, err := dc.ring.Get(key)
	if err != nil {
		return false, err
	}

	if !node.IsHealthy() {
		return dc.failoverExists(ctx, key, node.ID(), ErrNodeUnhealthy)
	}

	exists, err := node.Cache().Exists(ctx, key)
	if err != nil && !errors.Is(err, cache.ErrNotFound) {
		return dc.failoverExists(ctx, key, node.ID(), err)
	}
	return exists, err
}

// Clear clears all data from all nodes (use with caution!). It is best-effort:
// callers receive an error when any node fails, but nodes already cleared are
// not rolled back.
func (dc *DistributedCache) Clear(ctx context.Context) error {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return err
	}
	defer finish()
	nodes := dc.ring.Nodes()

	var firstErr error
	cleared := 0
	unhealthy := 0
	for _, node := range nodes {
		if err := ctx.Err(); err != nil {
			return errors.Join(firstErr, err)
		}
		if !node.IsHealthy() {
			unhealthy++
			if firstErr == nil {
				firstErr = ErrNodeUnhealthy
			}
			continue
		}

		err := node.Cache().Clear(ctx)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if err == nil {
			cleared++
		}
	}

	if len(nodes) == 0 {
		return ErrNoNodesAvailable
	}
	if cleared == 0 {
		return firstErr
	}
	if firstErr != nil {
		return fmt.Errorf("distributed: clear partially failed after clearing %d node(s), %d unhealthy: %w", cleared, unhealthy, firstErr)
	}

	return nil
}

// Incr increments an integer value
func (dc *DistributedCache) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return 0, err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	nodes, err := dc.replicationNodes(key)
	if err != nil {
		return 0, err
	}

	return dc.incrReplicas(ctx, nodes, key, delta)
}

// Decr decrements an integer value
func (dc *DistributedCache) Decr(ctx context.Context, key string, delta int64) (int64, error) {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return 0, err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	nodes, err := dc.replicationNodes(key)
	if err != nil {
		return 0, err
	}

	if delta == math.MinInt64 {
		return 0, fmt.Errorf("%w: integer overflow", cache.ErrNotInteger)
	}
	return dc.incrReplicas(ctx, nodes, key, -delta)
}

// Append appends data to an existing value
func (dc *DistributedCache) Append(ctx context.Context, key string, data []byte) error {
	ctx, finish, err := dc.begin(ctx)
	if err != nil {
		return err
	}
	defer finish()
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.TotalRequests, 1)
	}

	nodes, err := dc.replicationNodes(key)
	if err != nil {
		return err
	}

	return dc.appendReplicas(ctx, nodes, key, data)
}

// AddNode adds a new node to the distributed cache
func (dc *DistributedCache) AddNode(node CacheNode) error {
	if dc == nil {
		return ErrClosed
	}
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.closed.Load() {
		return ErrClosed
	}

	// Add to hash ring
	if err := dc.ring.Add(node); err != nil {
		return err
	}

	// Add to health checker
	if err := dc.healthChecker.AddNode(node); err != nil {
		_ = dc.ring.Remove(node.ID())
		return err
	}

	// Increment rebalance events
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.RebalanceEvents, 1)
	}

	return nil
}

// RemoveNode removes a node from the distributed cache
func (dc *DistributedCache) RemoveNode(nodeID string) error {
	if dc == nil {
		return ErrClosed
	}
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if dc.closed.Load() {
		return ErrClosed
	}

	// Remove from health checker
	dc.healthChecker.RemoveNode(nodeID)

	// Remove from hash ring
	if err := dc.ring.Remove(nodeID); err != nil {
		return err
	}

	// Increment rebalance events
	if dc.metrics != nil {
		atomic.AddUint64(&dc.metrics.RebalanceEvents, 1)
	}

	return nil
}

// Nodes returns all nodes in the distributed cache
func (dc *DistributedCache) Nodes() []CacheNode {
	return dc.ring.Nodes()
}

// NodeHealth returns the health status of a node
func (dc *DistributedCache) NodeHealth(nodeID string) (HealthStatus, error) {
	if err := dc.ensureOpen(); err != nil {
		return HealthStatusUnhealthy, err
	}
	return dc.healthChecker.GetNodeStatus(nodeID)
}

func (dc *DistributedCache) ensureOpen() error {
	if dc == nil || dc.closed.Load() {
		return ErrClosed
	}
	return nil
}
