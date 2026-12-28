# x/messaging/mq

This experimental package belongs to [x/messaging](../../../docs/modules/x/messaging/README.md).
Use it directly for queue storage, worker coordination or broker operations.
The [package primer](../../../docs/modules/x/messaging/mq/README.md) covers lease ownership and deployment.

| Use case | Entry point | Recovery |
| --- | --- | --- |
| Local event subscribers | `NewInProcBroker` | Subscribers receive live events. Optional KV history requires explicit recovery or replay. |
| Single-process queue | `NewTaskQueue` with `store.NewMemory` | Retry and dead-letter state last until process exit. |
| Competing workers across processes | `NewTaskQueue` with `store.NewSQL` | Use the [SQL migration](../../../docs/MQ_TASK_QUEUE_SCHEMA.md) and application-owned receipts. |

## Quick start

Run the [executable examples](example_test.go) from the repository root.

```sh
go test -v -run '^(ExampleNewWorker|Example_basicPubSub|Example_persistence)$' ./x/messaging/mq
```

### Durable Task Queue (Quick Start)

1. Apply the migration and pass the database handle to `mqstore.NewSQL(db, mqstore.DefaultSQLConfig())`. Import `github.com/birdordev/plumego/x/messaging/mq/store` as `mqstore`.
2. Use this store in place of the in-memory store in `ExampleNewWorker`. Register handlers before calling `worker.Start(ctx)`. Start returns immediately.
3. Check enqueue errors. A handler returning nil requests acknowledgment. Commit business receipts with the effect before returning.
4. Call `worker.Stop(stopCtx)` with a fresh, bounded context before closing the database. To drain normally, keep the start context live until Stop returns. After cancellation, Stop hands off inactive claims. Check its error and allow unreleased claims to expire.

Completion lookup, retry, paused-claim release and dead-letter writes use the earlier of the last confirmed lease and the operation timeout. Adapters must honor context cancellation. A blocked lookup that reaches expiry leaves the claim for recovery.

The memory store drops payloads and metadata on acknowledgment or expiry cleanup. It keeps task IDs and tenant dedupe keys for its lifetime. Dead letters retain their payloads for replay. Use SQL with a retention policy for long-lived queues.

### SQL reservation options

- **Tenant-scoped reservation**: `SQLStore.ReserveTenant` limits both selection and inline expiration to the supplied tenant. Shared workers use `Reserve`.
- **Targeted reservation**: `SQLStore.ReserveTenantTask` limits selection and inline expiration to one task ID within the supplied tenant, while applying the existing topic, lease, and SQL store configuration rules. It is useful for isolated maintenance or acceptance workers that receive a preselected task.
- **PostgreSQL tenant rotation**: Configure `SQLConfig.TenantRotationTable` with a trusted table containing a `tenant_id` primary key and a nullable `last_turn bigint DEFAULT nextval(...)` backed by an increasing sequence. Register each tenant with a null turn. `Reserve` prefers the longest-waiting eligible tenant and returns a batch within that tenant using normal task priority and timing. The lease and turn advance in one statement and transaction. If rotation yields no lease, the same transaction attempts ordinary reservation so other consumers' locks cannot strand ready work. `ReserveTenant` keeps its tenant scope and leaves the rotation cursor untouched.
- **PostgreSQL reservation scope**: Set `SQLConfig.ReservationScopeTable` to a trusted table or view exposing eligible `task_id` values. Scope membership should remain fixed through retries and lease recovery. Both reservation paths, inline expiration, `ExpireBatch` and `NextAvailable` use this scope. Rotation and blocked-claim rules still govern reservation eligibility. Insert, acknowledgement and retry continue to use the original task IDs.
- **PostgreSQL expiration cleanup**: Inline cleanup skips expired rows locked by other transactions. Expired tasks stay ineligible for reservation. Later reservations or `ExpireBatch` can clean up the skipped rows after their locks are released.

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
// Reuse a configured PostgreSQL database handle.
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

### Metrics and attempt logs

Pass the same `mq.MetricsObserver` to `mq.WithQueueMetricsObserver` and `WorkerConfig.MetricsObserver` to collect queue operations and worker latency. Enable `SQLConfig.EnableAttemptLog` only with a retention policy. Use `AttemptLogHook` to count errors by operation without logging task data or driver details.

## In-process broker

Use `broker, err := mq.NewInProcBroker(nil, mq.WithConfig(cfg))` with `cfg := mq.DefaultConfig()`. Check the error before use. A nil backend selects the built-in broker. A supplied backend stays with the caller on construction failure and is closed by a successfully constructed broker.

- Subscribe before publishing. Pass a context that lives as long as the subscription. The built-in backend cancels regular, batch and ACK subscriptions when that context ends. Call `Cancel` for early removal and close the broker on shutdown.
- Check `HealthCheck().Metrics.LastError` with metrics enabled. A successful publish can still have a persistence error. A recovered panic records an operation and timestamp. Only an explicitly configured panic handler receives the raw value. Keep it out of logs.
- Use `UpdateConfig` for live settings such as metrics or the default ACK timeout. Recreate the broker to switch ACK, transaction, dead-letter or persistence support, change an active persistence path, or cross the zero threshold for TTL tracking or memory sampling. Unsupported changes return `ErrInvalidConfig` and leave the prior settings intact.
- Cluster mode is unavailable. A broker transaction buffers messages until commit. Use an application transaction for atomic business effects.

See [compiled examples](example_test.go) for priority, TTL, acknowledgments, transactions, dead letters, recovery, batch operations and health monitoring.

## Verification

```sh
go test -race -timeout 60s ./x/messaging/mq/...
go vet ./x/messaging/mq/...
go test -run '^$' -bench=. -benchtime=1x ./x/messaging/mq
```
