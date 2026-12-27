# net/mq - In-Process Message Broker

A high-performance, feature-rich in-process message broker for Go applications.

## Features

### ✅ Core Features (Production-Ready)

- **Basic Pub/Sub**: Topic-based message routing with multiple subscribers
- **Priority Queue**: Message ordering based on priority levels (Lowest to Highest)
- **Message TTL**: Automatic expiration with time-to-live support
- **ACK/NACK**: Message acknowledgment with timeout and automatic retry
- **Batch Operations**: Efficient batch publishing and subscribing
- **Memory Management**: Configurable memory limits with automatic enforcement
- **Metrics & Observability**: Built-in metrics collection and health checks

### ✅ Advanced Features (Stable)

- **Transactions**: Atomic message publishing with commit/rollback support
- **Dead Letter Queue**: Failed message handling with reason tracking
- **Persistence**: Message persistence with automatic recovery using store/kv backend
- **Message Recovery**: Replay persisted messages after broker restart

### ✅ Durable Task Queue (SQL-backed)

- **Task leasing**: Reserve/ack with lease timeouts for competitive consumers
- **Tenant-scoped reservation**: `SQLStore.ReserveTenant` limits both selection and inline expiration to the supplied tenant. Shared workers use `Reserve`.
- **Targeted reservation**: `SQLStore.ReserveTenantTask` limits selection and inline expiration to one task ID within the supplied tenant, while applying the existing topic, lease, and SQL store configuration rules. It is useful for isolated maintenance or acceptance workers that receive a preselected task.
- **PostgreSQL tenant rotation**: Configure `SQLConfig.TenantRotationTable` with a trusted table containing a `tenant_id` primary key and a nullable `last_turn bigint DEFAULT nextval(...)` backed by an increasing sequence. Register each tenant with a null turn. `Reserve` prefers the longest-waiting eligible tenant and returns a batch within that tenant using normal task priority and timing. The lease and turn advance in one statement and transaction. If rotation yields no lease, the same transaction attempts ordinary reservation so other consumers' locks cannot strand ready work. `ReserveTenant` keeps its tenant scope and leaves the rotation cursor untouched.
- **PostgreSQL reservation scope**: Set `SQLConfig.ReservationScopeTable` to a trusted table or view exposing eligible `task_id` values. Scope membership should remain fixed through retries and lease recovery. Both reservation paths, inline expiration, `ExpireBatch` and `NextAvailable` use this scope. Rotation and blocked-claim rules still govern reservation eligibility. Insert, acknowledgement and retry continue to use the original task IDs.
- **PostgreSQL expiration cleanup**: Inline cleanup skips expired rows locked by other transactions. Expired tasks stay ineligible for reservation. Later reservations or `ExpireBatch` can clean up the skipped rows after their locks are released.
- **Retry & DLQ**: Release with backoff, move to dead letter on exhaustion
- **Pluggable storage**: `TaskStore` interface with SQL and in-memory stores
- **Schema**: See `[SQL task queue schema](../../../docs/MQ_TASK_QUEUE_SCHEMA.md)` for recommended SQL tables
- **Attempt audit**: Optional attempt logging via `SQLConfig.EnableAttemptLog`
- **Metrics**: Queue operations emit `ObserveMQ` with `queue_*` operations
- **Graceful shutdown**: Stop drains in-flight tasks. On timeout, it cancels execution and releases claims that are safe to hand off. Active handlers keep their leases until expiry.
- **Duplicate protection**: Optional `TaskDeduper` hook to skip tasks already processed

### Durable Task Queue (Quick Start)

```go
// import mqstore "github.com/birdordev/plumego/x/messaging/mq/store"
// Supply an application-owned database handle with the migration applied.
store := mqstore.NewSQL(db, mqstore.DefaultSQLConfig())

queue := mq.NewTaskQueue(store)
worker := mq.NewWorker(queue, mq.WorkerConfig{
    ConsumerID:  "worker-1",
    Concurrency: 8,
})

worker.Register("sms.send", func(ctx context.Context, task mq.Task) error {
    // process task.Payload
    return nil
})

go worker.Start(context.Background())

_ = queue.Enqueue(context.Background(), mq.Task{
    ID:       "task-1",
    Topic:    "sms.send",
    TenantID: "tenant-a",
    Payload:  []byte(`{\"to\":\"13800000000\"}`),
}, mq.EnqueueOptions{})
```

### Duplicate Protection (Optional)

Use a `TaskDeduper` to recover a missing Ack after completion. Lookup and
mark are separate. Two consumers can both see a miss. Commit a unique
tenant-scoped receipt with the business effect before returning success.

| Observation | Worker action |
| --- | --- |
| Lookup failed | Report through `DedupeErrorHook`. Skip execution and Ack. Apply the retry policy and attempt limit. |
| Already complete | Ack without executing or renewing the marker. |
| Handler succeeded but marking failed | Report through `DedupeErrorHook` and request dead-lettering. Reconcile the receipt before replay. |
| Ack failed | Retry a transient failure once within budget. Report unresolved writes through `FinalizationErrorHook`. After lease expiry a live marker suppresses re-execution. |

Shutdown, loss of ownership or failed dead-letter writes can leave a claim
for lease recovery. Neither the marker nor Ack is atomic with business writes.
Keep error hooks short and redact raw tasks, keys and driver errors.

#### Upgrade worker keys

`DedupeKeyFunc` returns the business component once per claim. Otherwise the
worker uses `Task.DedupeKey`, falling back to the task ID. Blank business keys
are rejected. The adapter receives `mq2:<hex tenant>:<hex component>`
(lowercase, exact bytes, empty tenant allowed). Check column capacity for the
prefix plus 5 bytes and twice the combined input length. This is reversible
encoding. Do not log it. Direct adapter calls still take trimmed keys.

Legacy keys can represent multiple tenants or even look like new keys.
Drain old workers and use a fresh isolated namespace. Rebuild live markers
only from trusted receipts with their remaining TTL. Quarantine ambiguous
records. Never fall back to reading legacy keys or run both versions against
the same queue. Before rollback, drain again and reconcile new effects
against the old namespace. No automatic migration is performed.

#### Adapter configuration

Both adapters reject blank keys and honor cancellation. A nonpositive TTL
uses the configured default (24 hours if unset). The first mark fixes the
expiry. Repeated KV marks previously renewed it. Use one shared KV adapter
per store and prefix. Keep enough capacity to avoid eviction. SQL requires
a matching completed record and request hash on duplicate insertion.
An unfinished or foreign record is a conflict.

Use the built-in KV adapter for persistence with TTL:

```go
kv, err := kvstore.NewKVStore(kvstore.DefaultConfig(dataDir))
if err != nil {
    return err
}
defer kv.Close()
deduper := mq.NewKVDeduper(kv, mq.KVDeduperConfig{
    Prefix:     "mq-v2",
    DefaultTTL: 24 * time.Hour,
})

worker := mq.NewWorker(queue, mq.WorkerConfig{
    ConsumerID: "worker-1",
    Deduper:    deduper,
    DedupeTTL:  24 * time.Hour,
})
```

Or use the SQL-backed deduper (requires an `idempotency_keys` migration and `github.com/birdordev/plumego/x/data/idempotency` for dialect constants):

```go
db, _ := sql.Open("postgres", os.Getenv("DATABASE_URL"))
deduper := mq.NewSQLDeduper(db, mq.SQLDeduperConfig{
    Dialect:    idempotency.DialectPostgres,
    Prefix:     "mq-v2",
    DefaultTTL: 24 * time.Hour,
})

worker := mq.NewWorker(queue, mq.WorkerConfig{
    ConsumerID: "worker-1",
    Deduper:    deduper,
    DedupeTTL:  24 * time.Hour,
})
```

### Queue Metrics

```go
collector := metrics.NewDevCollector(metrics.DefaultDevCollectorConfig())
queue := mq.NewTaskQueue(store, mq.WithQueueMetricsObserver(collector))

worker := mq.NewWorker(queue, mq.WorkerConfig{
    ConsumerID:       "worker-1",
    Concurrency:      8,
    MetricsObserver: collector,
})
```

### Attempt Log (Optional)

```go
cfg := mqstore.DefaultSQLConfig()
cfg.EnableAttemptLog = true
cfg.AttemptLogHook = func(ctx context.Context, info mqstore.AttemptLogError) {
    log.Printf("attempt log failed op=%s task=%s attempt=%d err=%v", info.Op, info.TaskID, info.Attempt, info.Err)
}

store := mqstore.NewSQL(db, cfg)
```

### ⚠️ Not Implemented

- **MQTT Protocol**: Interface defined, implementation pending
- **AMQP Protocol**: Interface defined, implementation pending
- **Cluster Mode**: Interface defined, implementation pending (requires distributed infrastructure)

## Installation

```bash
go get github.com/birdordev/plumego
```

## Quick Start

### Basic Pub/Sub

```go
broker := mq.NewInProcBroker(pubsub.New())
defer broker.Close()

ctx := context.Background()

// Subscribe
sub, _ := broker.Subscribe(ctx, "events", mq.SubOptions{BufferSize: 10})
defer sub.Cancel()

// Publish
msg := mq.Message{ID: "msg-1", Data: "Hello World"}
broker.Publish(ctx, "events", msg)

// Receive
received := <-sub.C()
fmt.Println(received.Data)
```

### With All Features

```go
// Configure broker
cfg := mq.DefaultConfig()
cfg.EnablePriorityQueue = true
cfg.EnableAckSupport = true
cfg.EnableTransactions = true
cfg.EnableDeadLetterQueue = true
cfg.DeadLetterTopic = "dlq"
cfg.EnablePersistence = true
cfg.PersistencePath = "/data/mq"

broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))
defer broker.Close()
```

## Usage Examples

### Priority Messages

```go
cfg := mq.DefaultConfig()
cfg.EnablePriorityQueue = true
broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))

highPriority := mq.PriorityMessage{
    Message:  mq.Message{ID: "urgent", Data: "Important task"},
    Priority: mq.PriorityHigh,
}
broker.PublishPriority(ctx, "tasks", highPriority)
```

### Message TTL

```go
ttlMsg := mq.TTLMessage{
    Message:   mq.Message{ID: "temp-1", Data: "Temporary data"},
    ExpiresAt: time.Now().Add(5 * time.Minute),
}
broker.PublishTTL(ctx, "temp", ttlMsg)
```

### Message Acknowledgment

```go
cfg := mq.DefaultConfig()
cfg.EnableAckSupport = true
broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))

// Publish with ACK requirement
ackMsg := mq.AckMessage{
    Message:    mq.Message{ID: "order-1", Data: "Process order"},
    AckID:      "ack-1",
    AckPolicy:  mq.AckRequired,
    AckTimeout: 30 * time.Second,
}
broker.PublishWithAck(ctx, "orders", ackMsg)

// Process and acknowledge
msg := <-sub.C()
// ... process message ...
broker.Ack(ctx, "orders", "ack-1")

// Or NACK for redelivery
broker.Nack(ctx, "orders", "ack-1")
```

### Transactions

```go
cfg := mq.DefaultConfig()
cfg.EnableTransactions = true
broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))

// Start transaction
txID := "tx-123"

// Add messages to transaction
broker.PublishWithTransaction(ctx, "orders", msg1, txID)
broker.PublishWithTransaction(ctx, "orders", msg2, txID)

// Commit (messages are delivered now)
broker.CommitTransaction(ctx, txID)

// Or rollback (messages are discarded)
broker.RollbackTransaction(ctx, txID)
```

### Dead Letter Queue

```go
cfg := mq.DefaultConfig()
cfg.EnableDeadLetterQueue = true
cfg.DeadLetterTopic = "dlq"
broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))

// Send failed message to DLQ
failedMsg := mq.Message{ID: "failed-1", Data: "Processing failed"}
broker.PublishToDeadLetter(ctx, "orders", failedMsg, "validation error")

// Monitor DLQ
dlqSub, _ := broker.Subscribe(ctx, "dlq", mq.SubOptions{BufferSize: 10})
for msg := range dlqSub.C() {
    log.Printf("Dead letter: %s", msg.Data)
}

// Check stats
stats := broker.GetDeadLetterStats()
fmt.Printf("DLQ count: %d\n", stats.TotalMessages)
```

### Persistence and Recovery

```go
cfg := mq.DefaultConfig()
cfg.EnablePersistence = true
cfg.PersistencePath = "/data/mq"
broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))

// Publish (automatically persisted)
msg := mq.Message{ID: "important-1", Data: "Critical data"}
broker.Publish(ctx, "critical", msg)

broker.Close()

// Restart broker
broker2 := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))

// Recover persisted messages
messages, _ := broker2.RecoverMessages(ctx, "critical", 100)

// Replay to subscribers
broker2.ReplayMessages(ctx, "critical", 100)
```

## Configuration

### Default Configuration

```go
cfg := mq.DefaultConfig()
// Returns:
// - MaxTopics: 0 (no limit)
// - MaxSubscribers: 0 (no limit)
// - DefaultBufferSize: 16
// - EnableMetrics: true
// - HealthCheckInterval: 30s
// - EnablePriorityQueue: true
// - EnableAckSupport: false
// - DefaultAckTimeout: 30s
// - MaxMemoryUsage: 0 (no limit)
// - EnableTransactions: false
// - TransactionTimeout: 30s
// - EnableDeadLetterQueue: false
// - EnablePersistence: false
```

### Custom Configuration

```go
cfg := mq.Config{
    EnableHealthCheck:        true,
    MaxTopics:                1000,
    MaxSubscribers:           100,
    DefaultBufferSize:        32,
    EnableMetrics:            true,
    HealthCheckInterval:      30 * time.Second,
    MessageTTL:               24 * time.Hour,
    EnablePriorityQueue:      true,
    EnableAckSupport:         true,
    DefaultAckTimeout:        30 * time.Second,
    MaxMemoryUsage:           500 * 1024 * 1024, // 500MB
    EnableTransactions:       true,
    TransactionTimeout:       60 * time.Second,
    EnableDeadLetterQueue:    true,
    DeadLetterTopic:          "dlq",
    EnablePersistence:        true,
    PersistencePath:          "/data/mq",
}

broker := mq.NewInProcBroker(pubsub.New(), mq.WithConfig(cfg))
```

## Message Types

### Basic Message

```go
type Message struct {
    ID   string
    Data any
}
```

### Priority Message

```go
type PriorityMessage struct {
    Message
    Priority MessagePriority // PriorityLowest to PriorityHighest
}
```

### TTL Message

```go
type TTLMessage struct {
    Message
    ExpiresAt time.Time
}
```

### ACK Message

```go
type AckMessage struct {
    Message
    AckID      string
    AckPolicy  AckPolicy  // AckNone, AckRequired, AckTimeout
    AckTimeout time.Duration
}
```

### Combined Messages

```go
// Priority + TTL
type PriorityTTLMessage struct {
    Message
    Priority  MessagePriority
    ExpiresAt time.Time
}

// ACK + TTL
type AckTTLMessage struct {
    Message
    AckID      string
    AckPolicy  AckPolicy
    AckTimeout time.Duration
    ExpiresAt  time.Time
}
```

## Health Monitoring

```go
// Check broker health
health := broker.HealthCheck()
fmt.Printf("Status: %s\n", health.Status)
fmt.Printf("Uptime: %s\n", health.Uptime)
fmt.Printf("Topics: %d\n", health.TotalTopics)
fmt.Printf("Subscribers: %d\n", health.TotalSubs)
fmt.Printf("Memory: %d bytes\n", health.MemoryUsage)

// Get metrics snapshot
if health.Metrics.TotalPublished > 0 {
    fmt.Printf("Published: %d\n", health.Metrics.TotalPublished)
    fmt.Printf("Delivered: %d\n", health.Metrics.TotalDelivered)
    fmt.Printf("Dropped: %d\n", health.Metrics.TotalDropped)
}
```

## Performance

- **Sharded storage**: 16 shards for concurrent access
- **Binary serialization**: Optimal performance for persistence
- **Compression**: gzip compression for stored messages
- **LRU eviction**: Automatic memory management
- **WAL**: Write-ahead logging for durability
- **Lock-free operations**: Where possible for high throughput

## Architecture

```
InProcBroker
├── pubsub.PubSub (core pub/sub)
├── priorityDispatcher (priority queue)
├── ackTracker (acknowledgment tracking)
├── ttlTracker (TTL management)
├── txManager (transaction management)
├── deadLetterManager (DLQ management)
└── persistenceManager (persistence backend)
    └── KVPersistence (store/kv integration)
```

## Testing

```bash
# Run all tests
go test ./net/mq/...

# Run with race detector
go test -race ./net/mq/...

# Run examples
go test -v -run Example ./net/mq/...

# Run benchmarks
go test -bench=. ./net/mq/...
```

## Thread Safety

All broker operations are thread-safe and can be called concurrently from multiple goroutines.

## Error Handling

Common errors:
- `ErrNotInitialized`: Broker not properly initialized
- `ErrBrokerClosed`: Broker has been closed
- `ErrInvalidTopic`: Invalid topic name
- `ErrMessageExpired`: Message has expired (TTL)
- `ErrTransactionNotFound`: Transaction ID not found
- `ErrTransactionTimeout`: Transaction exceeded timeout
- `ErrMemoryLimitExceeded`: Memory usage exceeded limit
- `ErrDeadLetterNotSupported`: DLQ not enabled

## Best Practices

1. **Always close the broker**: Use `defer broker.Close()`
2. **Cancel subscriptions**: Use `defer sub.Cancel()`
3. **Handle context cancellation**: Check `ctx.Err()` in long-running operations
4. **Set appropriate buffer sizes**: Based on expected message volume
5. **Use transactions for atomicity**: When multiple messages must be delivered together
6. **Enable persistence for critical data**: Messages survive broker restarts
7. **Monitor dead letter queue**: Track and investigate failed messages
8. **Set memory limits**: Prevent unbounded growth in production

## Examples

See `example_test.go` for comprehensive examples of all features.

## License

See LICENSE file in the repository root.

## Contributing

Contributions are welcome! Please ensure:
- All tests pass
- Code is formatted with `gofmt`
- New features include tests and documentation
- Breaking changes are clearly documented
