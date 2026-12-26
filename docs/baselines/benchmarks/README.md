# Plumego Benchmarks

Raw JSON and JSONL files under `.local/benchmarks/` are local artifacts.
Historical replay commands require the corresponding files. A fresh checkout
can run `make performance BASE_DIR=/path/to/base` and `make performance-tail BASE_DIR=/path/to/base` without prior reports.

The v1.1.0 results are historical. Sequential fixtures create requests and
recorders inside the timed loop. Parallel fixtures use a shared request.
The historical scale fixture used the registration pattern as a request URI
and used colon parameters for Chi. Avoid framework rankings or allocation
attribution from these tables. See the [current protocol](../../../reference/benchmark/README.md)
and [performance review](../../../tasks/performance-review.md) for separate
dispatch, allocation, contention, compression and loopback measurements.

## Historical Results (v1.1.0)

See [`results-v1.1.0.md`](./results-v1.1.0.md) for full raw output.

### Summary (medians, sequential dispatch)

| Scenario | Plumego | Chi | Gin | Echo |
|---|---|---|---|---|
| Static route (ns/op) | 4208 | 4110 | 3780 | 3721 |
| Single param (ns/op) | 4291 | 4547 | 3773 | 3743 |
| Multi-param (ns/op) | 4233 | 4705 | 3892 | 4023 |
| Scale-100 routes (ns/op) | 4342 | 4405 | 3981 | 5398 |
| Scale-500 routes (ns/op) | 6034 | 6258 | 5593 | 5508 |
| 404 not found (ns/op) | 6140 | 6596 | 5937 | 8608 |

### Summary (medians, parallel dispatch)

| Router | ns/op | allocs/op |
|---|---|---|
| Plumego | 663 | 7 |
| Chi | 1013 | 8 |
| Gin | 285 | 4 |
| Echo | 231 | 4 |

## Running the current suite

```bash
cd reference/benchmark
go test -bench=. -benchmem -count=3 ./...
```

Record hardware, Go version, revision, GOMAXPROCS and cache state alongside the raw output.

## Running Router-Only Benchmarks

```bash
go test -bench=BenchmarkOpt -benchmem -count=3 ./router/
```

This covers static, single-param, multi-param, wildcard, many-route scale,
deep-path, parallel, and path-normalization scenarios without the full HTTP
stack overhead.
