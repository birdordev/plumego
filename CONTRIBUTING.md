# Contributing to Plumego

Thank you for your interest in contributing! This document covers everything
you need to get a change merged. The short version: keep changes scoped, run
`make validate-diff` before pushing, and let the boundary checks tell you
what else needs attention.

For the full operational rules (module boundaries, anti-patterns, task
routing), read [`AGENTS.md`](AGENTS.md) — it is the authoritative guide for
both humans and AI coding agents working in this repository.

## Prerequisites

- **Go 1.26+** (the version declared in `go.mod`).
- **Make and Node.js 24** for `make check` and `make gates`. The tooling
  tests use Node.js built-ins.
- **pnpm** for `make website-gates`. **golangci-lint v2** for `make lint`.

## Repository Layout

| Path | What lives here | Dependency rule |
| --- | --- | --- |
| `core`, `router`, `contract`, `middleware`, `security`, `store`, `health`, `log`, `metrics` | Stable roots (GA) | **stdlib only**, never import `x/*` |
| `x/*` | Extensions (beta / experimental) | Part of the root module and subject to its stdlib-only rule |
| `reference/*` | Reference applications | Separate modules with their own `go.mod` and a `replace` directive |
| `cmd/plumego` | CLI and scaffolding | Separate module |
| `internal/checks` | Boundary/quality checkers | Repo-internal |
| `docs`, `specs`, `tasks` | Control plane (rules, manifests, milestones) | — |
| `website` | Documentation site (Astro) | Node toolchain |

## Making a Change

1. **Pick the owning module.** Every capability has exactly one home; see the
   "Where To Work" table in `AGENTS.md` and `specs/task-routing.yaml`. If
   ownership is unclear, open an issue before writing code.
2. **Read the module manifest.** Before editing module behavior, read the
   target `<module>/module.yaml`.
3. **Keep the diff scoped.** One primary module per change; no opportunistic
   refactors. Public API changes to stable roots require explicit discussion
   first — open an issue.
4. **Add tests next to the behavior you changed.** Handler tests use
   `httptest`; domain logic is tested independently of HTTP wiring.
5. **Sync docs only for what you implemented** — behavior, API, config,
   security, lifecycle, or boundary changes. See
   [Documentation Sync](#documentation-sync) below.

## Validation

Run checks in this order; stop at the first failure.

```bash
make fmt             # gofmt -w (run first)
make lint            # golangci-lint, zero-finding gate (needs golangci-lint v2 on PATH)

# Preferred for a focused diff: selects the minimal gate profile
make validate-diff

make gates

# Only when you touched website/ or sources that feed website/src/generated/
make website-gates
```

`make gates` runs `make go-gates` before `make cli-check`. The first target
runs source checks, root and reference vet, root race tests, reference tests,
and the 90% stable-module coverage gate. The second runs CLI vet and race
tests. Run `make cli-check` on its own to reproduce a CLI-only failure.

### Local quality review

`make check` refreshes `.local/quality/quality-report.json`. Use
`make quality-report` to run only the Go source scan across the nine stable
roots, the CLI and all `x/*` extensions. Each entry includes the function and source location.
Review the following signals in context.

- `branch_count` counts control-flow decisions, switch/select clauses and
  short-circuit operators, including nested closures. It reports 20 or more.
- `duplicate_body` links identical formatted function bodies spanning at
  least 15 source lines to their first occurrence.
- `test_sleep` locates direct `time.Sleep` calls in test files. Virtual
  clock tests can intentionally use these calls. The `clock` field marks calls
  inside inline `testing/synctest.Test` callbacks as `synctest`. Other calls
  carry `review`, including shared helpers where the caller controls the clock.
  Only the review count contributes to sleep trend warnings.

The scan skips generated files, test fixtures and vendored dependencies.
Parsing and I/O errors fail the check. `make quality-check` (included in
`make check`) rejects functions with 20 or more decisions. The extension
baselines in `specs/extension-complexity.json` and
`specs/extension-test-waits.json` have no exceptions. Keep both empty.
The JSON report survives threshold failures. Direct `time.Sleep` calls inside inline
`synctest.Test` callbacks use virtual time and do not consume the allowance.
Shared helpers are reviewed conservatively. Use explicit synchronization for
work completion and virtual time for deadlines and expiration.
Review duplicates in their
ownership context, especially across independent extension families.
Use the strict deprecation inventory check before removing compatibility APIs.

### Gate throughput and history

`make boundary-check` builds all nine programs in one Go invocation and
runs them in order, stopping at the first failure. The temporary binaries
live under `.local` until the command exits. Detailed timing mode uses the
same build and reports `boundary-build` separately from each binary.
Inside `make check`, the `check-build` stage compiles the nine boundary tools,
stable API checker, documentation runner and quality scanner together.
The temporary directory is unique to the run and removed on success or
failure. Each check still runs separately. Dependency rules and internal
caller checks share parsed imports for the duration of one scan.
The workflow check reports elapsed time by phase on stderr. Task card
validation uses at most four readers and reports errors in file order.
Use `GATE_CACHE=local make gates` to isolate the Go build cache in
`.local/go-build` across repeated runs. The first run starts cold.
Formatting, import checks and the deprecation inventory skip the root `.local/` tree so
local build caches and temporary Go files do not affect these checks.

Reference vet and test run up to two modules concurrently, with separate
Go commands for each module. Use `REFERENCE_JOBS=1 make gates` for serial
execution, or choose a value from 1 through 8. After a failure, running
modules finish and no new work is admitted. Use `GATE_TIMING=1 make gates`
for per-module durations and cache counts. Top-level stages remain serial.

Detailed timings append one JSON object per command to
`.local/quality/command-timings.jsonl`. Compare elapsed time (`ms`), process
launch (`spawnedMs`), and time to first stdout (`firstOutputMs`, null for
silent commands). On macOS and Linux with /usr/bin/time, `cpuMs` sums user
and system CPU time, which can exceed elapsed time for parallel work.
Compare `load1` with `parallelism` and inspect voluntary and involuntary
context switches, major faults and block I/O counts where available.
Missing counters are null. Counts cannot establish wait durations or
distinguish cached reads from an idle disk. Use repeated runs on the same
host and compare the same phases. Cache counts refer to test results only. To isolate startup and package
loading, run these probes from the same checkout with the same environment.

```sh
node internal/tools/gate-timing.mjs startup version
node internal/tools/gate-timing.mjs load -C reference/standard-service list -deps ./... >/dev/null
GATE_TIMING=1 node internal/tools/gate-timing.mjs reference-vet reference/standard-service/go.mod
GATE_TIMING=1 node internal/tools/gate-timing.mjs reference-test reference/standard-service/go.mod
```

A large elapsed time with little CPU time warrants checking host contention,
filesystem latency and cache access. These measurements alone cannot identify
which resource caused a wait. Keep timing probes out of benchmark runs.

Run `make quality-history` to summarize `.local/quality/history.jsonl`.
The check, Go, CLI and full gate targets record durations and exit status.
Checks also record finding counts. Completed `make performance` and
`make performance-tail` comparisons retain their summaries and failures.
Match platform, architecture, processor settings and job counts when
comparing runs. A duration warning indicates a run over 125% of the median
of the previous three to five successful samples. Warnings are advisory.
Inspect the corresponding stage and cache counts before attributing a
slowdown to code. Failed measurements stay visible and do not train the
duration baseline. CI retains the reports as job artifacts.

`durationSeconds` compares successful total and per-stage durations in
append order. Cache mode and detailed timing mode have separate histories.
Older records without those fields form their own group. The report skips
failed runs and inconsistent stage totals and counts them in `excluded`.
It compares two adjacent, equally sized windows of up to 100 samples each.
With fewer than ten usable observations it shows only the recent distribution.
Nearest-rank P95 and P99 require 20 and 100 samples per window respectively.
Missing percentiles are null. The advisory `regressions` list flags P50,
P95 or P99 above 125% of the corresponding positive baseline. A timing
warning alone does not identify a cause or change the gate exit status.

### Cache permissions in a sandbox

If the sandbox denies writes under the default Go cache paths, rerun
with temporary writable locations. CLI tests generate temporary Go modules,
so their checksum database state under `GOPATH` also needs a writable path.

```sh
gate_cache="$(mktemp -d "${TMPDIR:-/tmp}/plumego-gates.XXXXXX")"
GOPATH="$gate_cache/gopath" \
GOCACHE="$gate_cache/build" \
GOMODCACHE="$gate_cache/modules" \
make gates
```

### Boundary checks

The boundary checks that `make gates` runs are also runnable individually:

```bash
go run ./internal/checks/dependency-rules
go run ./internal/checks/cross-extension-deps
go run ./internal/checks/agent-workflow
go run ./internal/checks/module-manifests
go run ./internal/checks/reference-layout
go run ./internal/checks/extension-maturity
go run ./internal/checks/extension-beta-evidence
go run ./internal/checks/deprecation-inventory -strict
go run ./internal/checks/public-entrypoints-sync
```

### Stable API snapshots

The exported surface of each stable root is snapshot-tested under
`docs/baselines/stable-api/snapshots/`. If you intentionally add or remove an
exported symbol in a stable root, regenerate the snapshot, e.g.:

```bash
go run ./internal/checks/extension-api-snapshot \
  -module ./security/... \
  -out docs/baselines/stable-api/snapshots/security-head.snapshot
```

CI fails on snapshot drift, so an unexpected diff means you changed a public
API — make sure that was intentional and documented in the PR.

## Commit Style

Commits follow [Conventional Commits](https://www.conventionalcommits.org/)
with a scope naming the affected module:

```
fix(security): make NewLimiter fail closed as documented
perf(log): build glog header without per-line fmt.Sprintf allocation
docs(x/ai,timeout,style): thread context into template load
test: remove boundary timing races from JWT and request-id tests
```

Keep the subject under ~72 characters; put the "why" in the body.

## Pull Requests

- Fill in [`.github/pull_request_template.md`](.github/pull_request_template.md);
  its scope/boundary and verification sections are not optional boilerplate —
  the boundary checkers and reviewers use them.
- CI runs the same gates as `make gates` plus a zero-finding golangci-lint
  check, fuzz smoke tests
  (`contract`, `security/jwt`, `security/password`, `router`, `x/websocket`),
  cross-platform build/vet checks (macOS and Windows, with the full test
  suite on macOS), CodeQL analysis, and the website build. A green local
  `make gates` plus `make lint` is the strongest signal your PR will pass.
- Dependency updates for GitHub Actions, `cmd/plumego`, the reference
  modules with third-party requirements, and the website are automated via
  [Dependabot](.github/dependabot.yml).
- Small, single-purpose PRs are reviewed fastest. A PR that spans a stable
  root, an extension, and a reference app will usually be asked to split.

## Documentation Sync

Some files are generated from source-of-truth documents. When you edit a
source in the left column, regenerate and commit the right column together:

| Source | Regenerates |
| --- | --- |
| `docs/release/roadmap.md` | `website/src/generated/roadmap.ts` |
| `docs/modules/*/README.md` | `website/src/generated/modules.ts` |
| `specs/task-routing.yaml` | `website/src/generated/routing.ts` |
| `README.md` + `specs/task-routing.yaml` | `website/src/generated/releases.ts` |
| `website/src/content/docs/**/*.mdx` | `website/src/generated/translation-lag.ts` |

Regeneration command: `make website-sync`.

## Reporting Security Issues

Do **not** open a public issue for security vulnerabilities — see
[`SECURITY.md`](SECURITY.md) for the private reporting process.

## License

By contributing, you agree that your contributions are licensed under the
MIT License that covers this repository.
