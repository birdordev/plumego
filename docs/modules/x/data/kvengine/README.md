# x/data/kvengine

> **Import path:** `github.com/birdordev/plumego/x/data/kvengine` — sub-package of [`x/data`](../README.md).

## Purpose

`x/data/kvengine` is a durable embedded KV engine with WAL, snapshots,
serializer selection (binary/JSON/auto-detect), compression, and engine-level
tuning. It owns everything that belongs above the stable `store/kv` primitive.

## Status

`experimental` — API not frozen. See [`docs/concepts/extension-maturity.md`](../../../../concepts/extension-maturity.md).

## Use this module when

- you need WAL-backed durability beyond the in-process `store/kv` store
- you need snapshot and replay capability
- you need configurable serialization format or compression
- you need per-shard tuning or flush-interval control

## Do not use this module for

- simple in-process key-value caching — use `store/kv`
- tenant-aware KV scoping — keep that in application code
- HTTP transport behavior

## Entry points

| Symbol | Purpose |
|---|---|
| `KVStore` | Main KV engine type |
| `NewKVStore` | Constructor; returns error on invalid config |
| `Options` | Engine configuration (shards, WAL sync mode, serializer, etc.) |
| `WALEntry`, `WALSyncMode` | WAL configuration types |
| `Serializer`, `BinarySerializer`, `JSONSerializer` | Serialization format types |

## Recovery and shutdown

Use a single writer per directory. Zero durations select defaults. Negative
durations and unknown serializer names fail during construction. Read-only
opens require an existing directory. Automatic detection preserves the existing
log encoding until a snapshot resets the log. A detected snapshot retains its
format on the next snapshot. JSON snapshots must have the expected magic
number, format and version. JSON keys must be valid UTF-8. A complete JSON
log record without a final newline remains readable and the next append
restores its separator.

Immediate writes flush and sync before becoming visible. If a write fails, the
engine attempts to truncate and sync back to the previous durable offset.
A rollback failure stops further writes. Interval mode acknowledges buffered
updates early. A failed flush can discard the whole unsynced batch, including
updates already visible in memory. Further writes, snapshots and close report
that failure. Check errors with `errors.Is`, stop using that instance and
reopen after repairing the storage. A torn record fails recovery with
`ErrInvalidEntry`. Keep a backup for an ambiguous or corrupt log.

Invalid options match `os.ErrInvalid`. Shard counts must be powers of two up
to 65,536. Always check `Close`. Its timeout covers background workers. A
filesystem call, an admitted write or snapshot cleanup can delay finalization.

### Checkpoints and compatible upgrades

Stop the writer before copying the **entire directory**. Keep the compression
setting unchanged. The v1 binary and JSON snapshot and log layouts are
preserved. Opening a legacy directory reads its existing files. The next
successful snapshot adds `snapshot.meta`, with SHA-256 digests of the previous
and pending snapshot during rotation and a CRC for the metadata. The digest
covers the exact stored bytes, including any compression. It detects accidental
corruption. It does not authenticate the writer. Removing the metadata loses
this check because a v1 directory has no sidecar.

The engine syncs the WAL, publishes the pending metadata, replaces and syncs
the snapshot, resets and syncs the WAL, then commits the metadata. Where
supported it syncs directory entries after publication. Windows lacks the
directory sync guarantee. Actual power-loss durability also depends on the
filesystem and device honoring sync and atomic replacement.

During recovery the old snapshot requires WAL replay. A matching pending
snapshot already covers that log. A writable open completes the rotation
before accepting new writes. A read-only open leaves the directory unchanged.
Ambiguous snapshots, checksum mismatches and missing checkpoint files fail
with `ErrInvalidEntry`. Preserve the directory and restore a consistent backup
if validation fails. Never truncate an unverified log to force startup.

For rollback, use the old reader only on a copy after a successful checkpoint
and clean shutdown. An older writer cannot maintain the sidecar. Restore a
pre-upgrade backup before resuming writes with it.

## Reopen a durable value

Run in an empty working directory. The example uses a temporary store and
checks the value through a separate read-only instance.

```go
package main

import (
    "fmt"
    "os"

    "github.com/birdordev/plumego/x/data/kvengine"
)

func main() {
    dir, err := os.MkdirTemp("", "kv-example-")
    if err != nil { panic(err) }
    defer os.RemoveAll(dir)
    db, err := kvengine.NewKVStore(kvengine.Options{DataDir: dir})
    if err != nil { panic(err) }
    if err := db.Set("state", []byte("ready"), 0); err != nil {
        _ = db.Close()
        panic(err)
    }
    if err := db.Close(); err != nil { panic(err) }

    reader, err := kvengine.NewKVStore(kvengine.Options{DataDir: dir, ReadOnly: true})
    if err != nil { panic(err) }
    value, err := reader.Get("state")
    if closeErr := reader.Close(); closeErr != nil { panic(closeErr) }
    if err != nil { panic(err) }
    fmt.Println(string(value))
    // Output: ready
}
```

## Validation

```bash
go test -race -timeout 60s ./x/data/kvengine/...
go vet ./x/data/kvengine/...
```
