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
SQL binds timestamps and expiry cutoffs in UTC. Check existing timestamp columns
and normalize historical wall times before mixing records written in different
zones. The SQLite reference tests portable queries, not server-specific dialects.

## Validation

```bash
go test -race -timeout 60s ./x/data/idempotency/...
go vet ./x/data/idempotency/...
```
