# x/data/sharding

> **Import path:** `github.com/birdordev/plumego/x/data/sharding` — sub-package of [`x/data`](../README.md).

## Purpose

`x/data/sharding` is a database sharding router that distributes SQL queries
across multiple `x/data/rw.Cluster` shards. It owns shard key resolution, SQL
query rewriting, configurable routing strategies, and cross-shard query policies.

## Status

`experimental` — API not frozen. See [`docs/concepts/extension-maturity.md`](../../../../concepts/extension-maturity.md).

## Use this module when

- you need horizontal partitioning of SQL data across multiple database clusters
- you need shard-key-based query routing with pluggable strategy selection
- you want explicit shard-scoped transactions with safe cross-shard denial

## Do not use this module for

- primary-replica splitting within a single shard — use `x/data/rw`
- storage interface definitions — those live in `store`
- HTTP transport behavior

## Routing strategies

| Strategy | Description |
|---|---|
| `Hash` | Consistent-hash shard key assignment |
| `Mod` | Modulo-based shard assignment |
| `Range` | Range-based shard assignment |
| `List` | Explicit key-to-shard mapping |
| `Custom` | Caller-supplied routing function |

## Cross-shard query policies

| Policy | Behavior |
|---|---|
| `Deny` (default) | Returns error on cross-shard queries |
| `First` | Routes to first shard, ignores others |
| `FirstSuccess` | Routes to first shard that succeeds |

## Query lifetime

`NewRouter` copies the shard slice and rejects nil clusters, nil options and
unknown policies. A successful router owns the clusters and closes them on
`Close`. The convenience constructor `New` rolls back already acquired shards
if a later acquisition fails.

For `CrossShardFirstSuccess`, a positive `WithMaxParallelShardQueries` bounds
both active attempts and worker goroutines. Nonpositive values allow all
candidates. A failure frees a slot. On success the router cancels the other
attempts and closes their late rows. The caller must close the winning rows
and keep the request context alive through iteration. Cancel the request
context when finished. Drivers should honor cancellation.

Canceling a cluster health check returns the completed prefix and the context
error. Unchecked shards receive no health classification.

## Validation

```bash
go test -race -timeout 60s ./x/data/sharding/...
go vet ./x/data/sharding/...
```

List strategies copy their input map. Use `AddMapping` and `RemoveMapping`
for live changes. Nil or non-comparable keys are ignored by the mutators and
rejected by `Shard`. See [configuration and reload behavior](../../../../../x/data/sharding/config/README.md).
