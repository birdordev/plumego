# x/data/idempotency

> **Import path:** `github.com/birdordev/plumego/x/data/idempotency` — sub-package of [`x/data`](../README.md).

## Purpose

`x/data/idempotency` provides durable idempotency provider implementations
behind the stable `store/idempotency` contract. It owns SQL-backed and KV-backed
providers along with duplicate-key deduplication policy.

## Status

This [beta surface](../../../../concepts/extension-maturity.md) belongs to the experimental x/data family.

## Use this module when

- you need durable (cross-restart) idempotency beyond the in-memory `store/idempotency` store
- you want SQL-backed idempotency keys with configurable table policy
- you want KV-engine-backed idempotency keys for non-SQL deployments

## Do not use this module for

- business-specific deduplication rules — keep those in application code
- `store/idempotency` interface changes
- HTTP transport behavior

## Entry points

| Symbol | Purpose |
|---|---|
| `SQLStore` | Durable SQL-backed idempotency store |
| `SQLConfig` | SQL store configuration (table name, dialect) |

Both stores classify a missing delete with `errors.Is(err, idempotency.ErrNotFound)`.
KV serializes mutations only for wrappers sharing one store in one process.
The lock registry uses weak store identities. Close the underlying store after
its last user exits. Registry cleanup follows garbage collection.
SQL binds timestamps and expiry cutoffs in UTC. Check existing timestamp columns
and normalize historical wall times before mixing records written in different
zones. The SQLite reference tests portable queries, not server-specific dialects.

SQL claims require a unique key and permission to read it. A positive
`DuplicateError` callback, PostgreSQL 23505, or a recognized driver message
triggers a read. Only a live row for the exact key suppresses the insert
error. Other constraint failures, lost connections and cancellations propagate.
A failed confirmation preserves both errors. Drivers with nonstandard duplicate
messages should supply a classifier using their typed error codes. Use a
case-sensitive key column and a UTC connection for MySQL DATETIME values.

## KV expiry at submission

Only a zero `ExpiresAt` requests unlimited retention. Under the shared lock,
the adapter rechecks a finite deadline after encoding and before submitting
the write. At or past that deadline, `PutIfAbsent` returns `false, ErrExpired`
and submits no claim. If a pending record expires after lookup, `Complete`
matches both `ErrNotFound` and `ErrExpired` via `errors.Is` and stores no
response. A record already missing or expired at lookup returns `ErrNotFound`.

Success confirms the write. The deadline can still pass during storage
queueing, persistence or a later read. Check the original business effect
before retrying a request whose outcome is uncertain.

## Key identity and upgrades

KV and SQL trim leading and trailing whitespace before claiming, looking up,
completing or deleting a key. Interior spaces remain significant. A blank
key is invalid. New records store the trimmed key.

Older KV writers could store a padded key that subsequent lookups missed.
Before enabling retries, pause old writers, back up the store and inspect
the affected prefix offline. Compare the key **after** the prefix with its
trimmed form. Check for collisions and reconcile request hashes and actual
business effects before migrating or replaying a request. Do not log keys
or response bodies. The adapter never merges or deletes legacy padded
entries when operating on the canonical key.

## Validation

```bash
go test -race -timeout 60s ./x/data/idempotency/...
go vet ./x/data/idempotency/...
```
