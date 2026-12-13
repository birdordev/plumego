# Durable workflows and operational verification

[Scheduler reference](README.md)

## Durable DAG workflows

Apply schema v30 and start one or more workflow dispatchers with
`go -C reference/with-scheduler run . -role workflow`. Existing Worker
pools execute node tasks according to their normal task contracts.

Send an authenticated `POST /workflows` with an `Idempotency-Key` and a
graph such as:

```json
{
  "nodes": [
    {"id":"prepare","task":{"topic":"demo.record","payload":{}}},
    {"id":"export","depends_on":["prepare"],"task":{"topic":"demo.compute","payload":{}}}
  ]
}
```

The API persists the graph and initial ready nodes before returning 202.
It accepts up to 64 nodes and 512 edges and rejects cycles, duplicate node
IDs and invalid dependencies. The same tenant, key and graph return the
same workflow ID. Use `GET /workflows/{id}` to inspect node states,
dependencies and the ordinary run IDs assigned at dispatch.

The queue transition and workflow transition commit together. A successor
becomes ready after every predecessor succeeds. An unsuccessful terminal node
skips its blocked descendants while independent branches continue. Dispatch
commits the queue insertion and its node linkage together. A restarted
dispatcher resumes ready nodes from PostgreSQL. A tenant at quota waits for
capacity while other workflows can dispatch. Individual workflow dead
letters remain visible. To retry a failed graph, create a new workflow with
a new idempotency key.

### Waiting for external signals

Apply schema v31. A node may specify a `wait` instead of a `task`:

```json
{
  "id":"approve",
  "depends_on":["prepare"],
  "wait":{"key":"review","actor":"approver","deadline":"2030-01-01T12:00:00Z"}
}
```

After its prerequisites succeed, the node enters `waiting` without
creating a queue task. The workflow dispatcher checks absolute deadlines
using PostgreSQL time. If the deadline passes without a signal, the node
fails and its blocked descendants are skipped.

Send `POST /workflows/{id}/signals` with `{"key":"review"}` before the
deadline. The request's authenticated tenant and API actor must match the
workflow and the actor named on the wait node. Run the sender's API with
its own credential and `SCHEDULER_API_ACTOR=approver`. The correlation key
identifies one wait within a workflow. It carries no authorization by itself.

An authorized signal can arrive while prerequisites are still running.
The API returns its persisted `received_at`. Repeating an accepted signal
returns the same receipt, including after the deadline. A new late signal
returns 410. Accepted signals, unresolved deadlines and newly ready
successors survive dispatcher downtime.

### Bounded fan-out and fan-in

Apply schema v32. A node may also specify a `fanout` template:

```json
{
  "id":"map",
  "fanout":{
    "count":1000000,
    "max_in_flight":64,
    "task":{"topic":"demo.record","payload":{}}
  }
}
```

The workflow dispatcher materializes up to 32 children per transaction,
with at most `max_in_flight` unconfirmed children for the node. The limit
accepts 1–256. It persists the next ordinal and terminal counters with queue
and child writes. Worker metadata carries `workflow_id`, `workflow_node`
and the one-based `workflow_ordinal`. A successful barrier makes its
successors eligible. A failed child is retained in the report while the
other children finish. A barrier with any failed or canceled child fails
and skips blocked successors.

`GET /workflows/{id}/fanouts/{node}/children?after=128` pages by ordinal,
returning up to 128 child run IDs, their states and result availability.
Use the existing run result endpoint with the child run ID.
`POST /workflows/{id}/fanouts/{node}/cancel` stops expansion immediately.
The workflow dispatcher cancels materialized children that can still be
canceled. Children with an already-committed result follow normal queue
finalization. The barrier can settle once the materialized children are
terminal. The number never created is `total - created`.

### Recoverable task checkpoints

Apply schema v33. CPU Workers handle `demo.checkpoint` submissions:

```json
{
  "topic":"demo.checkpoint",
  "payload":{"shards":2,"items_per_shard":8,"segment_size":3,"output_version":2}
}
```

The example divides deterministic output into independently committed
segments. It supports 1–32 shards, 1–10,000 items per shard, and 1–256 items
per segment, with output formats 1 and 2. Choose segment size and Worker
timeout together for large jobs. The output version is pinned to the run.

A short PostgreSQL transaction verifies the live claim and commits the
segment digest together with its shard cursor and claim generation. After
lease takeover, the new Worker reads each shard's last committed offset.
It recomputes any uncommitted segment. Finished segments retain their
original generation. The ordinary run result is committed after every
shard reaches its end. `GET /runs/{id}/checkpoints` returns the tenant's
output version, offsets and last committing generations. The demonstration
uses PostgreSQL for both its cursor and its segment output.

### Workflow compensation and manual intervention

Apply schema v34. A workflow task can use
`{"topic":"demo.reserve","payload":{"quantity":7}}`. The short Worker
commits the reservation, its result receipt and a compensation record
together. If the workflow fails, the workflow dispatcher schedules release
tasks for committed reservations in reverse order. Failed releases retry
through the normal Worker policy with a three-attempt budget. A release
that exhausts its budget moves to `manual` and holds earlier compensations.

`GET /workflows/{id}/compensations` lists the tenant's reservations and
compensation states. Pass the returned `next_after` as `after` for the
next page. The workflow retains its failure state after releasing its
reservations.

For manual intervention, set `SCHEDULER_COMPENSATION_ACTOR` to the trusted
actor name used by the operator API process. That process must authenticate
the operator's own credential and use the matching `SCHEDULER_API_ACTOR`.
Send `POST /workflows/{id}/compensations/{reservation_run_id}` with an
`Idempotency-Key` and either `{"action":"retry"}` or
`{"action":"release"}`. The former schedules a fresh compensation run.
The latter applies the same release directly. Both reuse the original
compensation effect key and write an audit entry. A repeated command key
with the same action returns the original successful status. This
reference uses a transactional PostgreSQL reservation and release.

### Versioned workflow definitions

Apply schema v35. Set `SCHEDULER_WORKFLOW_RELEASE_ACTOR` to the trusted
publisher's API actor. The publisher uses their own credential and a
matching `SCHEDULER_API_ACTOR`.

- Publish an immutable graph with
  `PUT /workflow-definitions/{name}/versions/{version}`. The body is the
  usual `{"nodes":[...]}` graph. Repeating the same version and graph is
  safe. A different graph for a published version returns 409.
- Activate a version with `PUT /workflow-definitions/{name}/active`, an
  `Idempotency-Key`, and `{"version":2,"expected_version":1}`. Use expected
  version 0 for the first activation. Roll back by activating a previously
  published version with a fresh key and the current expected version.
  Retrying an old command with its original key after a rollback returns
  its original success without applying that release again.
- Start a named workflow with `POST /workflows` and
  `{"definition_name":"review"}`. Optionally set `definition_version` to
  pin a specific version. The active version is resolved once for a new
  start; an idempotent retry keeps the original instance. Inline graphs
  continue to work.

`GET /workflows/{id}` shows the pinned definition and version. Each
instance stores its own graph and task contracts, so existing work
continues after changing the default. For a rollout that also changes
task versions, keep compatible Worker pools for both sets of queue topics
until the older in-flight instances have finished.

### Event-driven workflows

Apply schema v36 and run the event consumer alongside the workflow
dispatcher and Worker pools:

```sh
go -C reference/with-scheduler run . -role events
```

A release-authorized API actor configures a feed with
`PUT /event-sources/{source}`, for example:

```json
{
  "definition_name":"review",
  "definition_version":1,
  "ingest_actor":"producer",
  "max_lateness_seconds":3600
}
```

The source binds an explicit, immutable workflow definition version. Its
designated producer submits `POST /event-sources/{source}/events` with
`offset`, `id`, `occurred_at`, and `payload`. Offsets start at 1. The
API acknowledges durable receipt even if an earlier offset is missing.
It rejects a changed event for an existing offset or ID. A duplicate
event at a later offset is recorded and advances the cursor when reached.
An event is late if its occurrence predates its receipt by more than the
source's lateness budget. The cursor advances across late events without
starting a workflow.

`GET /event-sources/{source}` returns the committed cursor and highest
received offset. `GET /event-sources/{source}/events/{offset}` returns
payload and outcome. The resulting workflow exposes its event source and
offset. Consumer replicas commit each position, deduplication and workflow
creation together.

An authorized publisher can replay up to 1,000 committed positions with
`POST /event-sources/{source}/replays`, an `Idempotency-Key`, and
`{"from":1,"to":100}`. Follow the response's `Location` for persisted
replay progress. Replay preserves original late and duplicate outcomes
and reuses any original workflow. It leaves the live cursor unchanged.

## PostgreSQL tests

Set `PLUMEGO_TEST_POSTGRES_DSN` to a dedicated test database with permission
to create and drop test schemas.

```sh
go -C reference/with-scheduler test -race -count=1 ./...
```

For a process-level smoke test, use an empty disposable database and Node.js 24.

```sh
node reference/with-scheduler/smoke.mjs
```

The smoke test starts and replaces API, scheduler and Worker processes
independently. It checks that both API replicas return the same run for a
repeated submission, the remaining scheduler continues materializing runs
after a replica exits, and a replacement Worker handles both task versions
after the v1-only Workers drain.

### PostgreSQL failover drill

Run the drill as a non-root user with Go, Node.js 24, and PostgreSQL server
and client commands on PATH. It creates two disposable, loopback-only
clusters and an independent receiver database in a temporary directory.

```sh
node reference/with-scheduler/failover-drill.mjs
```

The primary waits for the named standby to apply commits before acknowledging
them. The drill records an accepted task and result, a live task claim, and
an HTTP event whose receiver commits before disconnecting. It verifies the
candidate's replay horizon and stops the old primary before promoting the
standby. The API rejects mutations until synchronous protection returns.
The old endpoint is rebuilt as a read-only standby and a test write must
fail. Retry uncertain submissions with the original idempotency key.

The JSON report separates writer readiness, restored synchronous protection,
API readiness, new confirmation, claim recovery, backlog drain, Outbox
confirmation and final reconciliation. It reports delivery attempts and
business effects independently. A second promotion checks that receipts
accepted under the restored synchronous protection reach the next writer.

### PostgreSQL point-in-time recovery drill

The restore drill takes a base backup, archives WAL, and restores an isolated
cluster to a named point. It verifies the schema, plan cursor, live claim,
prior result and Outbox acknowledgement while delivery remains paused on the
restored cluster. A separate receiver retains a later inventory change. The
reconciliation role identifies that effect before any replay. The drill then
recreates the missing run with its original request and business keys,
resumes delivery, and verifies that reconciliation has no remaining differences
and the receiver applied the business effect only once.

```sh
node reference/with-scheduler/restore-drill.mjs
```

### Capacity baseline

Run the complete local benchmark with the same prerequisites as the failover
drill. It creates and removes its own databases and service processes.

```sh
node reference/with-scheduler/load-baseline.mjs > baseline.json
```

The JSON report covers sustained short tasks, long I/O, simultaneous
schedules, a hot tenant, first-attempt failures and a primary failover
with confirmed backlog. For the sample profile, metric definitions and
bottleneck observations, see [capacity baseline](load-baseline.md).
For mixed workload gates and connection budgets, see [mixed load certification](load-baseline.md#混合负载认证)
and the [production certification runbook](production-certification.md).

## Tenant capacity

A tenant starts with limits of 10,000 pending runs, 64 MiB of pending payloads,
and 1,000 schedule definitions. Version 6 backfills usage from current rows.
Queued and leased runs count against the same budget. Cancellation, ACK,
expiry, and dead-letter transitions release it. Requeueing a dead-letter run
reserves capacity again.

The API returns `429` with `Retry-After` for a new command that would exceed a
limit. A successful command can still be replayed with its original
idempotency key. A due periodic schedule whose tenant is full keeps its cursor
until capacity becomes available. Its misfire policy then determines catch-up.

Schema v39 allows a per-tenant write rate for direct, batch and manual trigger
commands. Only new instances consume it. The optional urgent budget is for
`high` priority submissions from the named deployment actor
(`SCHEDULER_API_ACTOR`). A batch exceeding either applicable budget rolls
back all new admissions. Automatic schedules retain their existing quota and
misfire rules. Configure a separate execution budget with scope `retry` and
the logical task type as its key to limit subsequent starts independently
of initial attempts.

Operators can set tenant-specific limits through the database before or after
the tenant's first request. For example, use parameters for the tenant and
limits in an operation equivalent to:

```sql
INSERT INTO scheduler_tenant_usage (tenant_id, max_pending_runs, max_pending_bytes, max_schedules)
VALUES ('tenant-a', 500, 4194304, 100)
ON CONFLICT (tenant_id) DO UPDATE
SET max_pending_runs = EXCLUDED.max_pending_runs,
    max_pending_bytes = EXCLUDED.max_pending_bytes,
    max_schedules = EXCLUDED.max_schedules;
```

## HTTP outbox delivery

To send to a separate service, configure the outbox role with
`SCHEDULER_OUTBOX_URL` and `SCHEDULER_OUTBOX_TOKEN`. The endpoint must use
HTTPS or a literal loopback IP for local testing. Configure all outbox
replicas for the same delivery mode and destination.

The sample receiver uses an independent PostgreSQL database configured via
`SCHEDULER_RECEIVER_DATABASE_URL`. Run the `receiver-migrate` role once, then
run `receiver -addr 127.0.0.1:8095` with the same token. For local use, set the
sender URL to `http://127.0.0.1:8095/events`.

The sender claims a short database lease, sends outside the transaction and
accepts a `204` confirmation. A timed-out lease can be reclaimed. The
receiver stores one receipt per event ID before acknowledging it. Regular
events send only that ID. Inventory events also carry the validated
business fields.

Inventory events add a versioned business command and transactional receiver
projection. See the [inventory and reconciliation runbook](production-certification.md#1-业务副作用与对账)
for setup, safe replay and consistency checks.

### Crash recovery verification

On Unix, the PostgreSQL integration suite starts real scheduler and Worker
child processes. It uses a disposable schema and advisory-lock barriers to
observe the failover boundaries. To run only these cases:

```sh
go -C reference/with-scheduler test -race -count=1 -run 'TestPostgres(WorkerProcess|SchedulerProcess)' ./...
```

The Worker tests kill one child before result commit, after commit but before
ACK, and after ACK. A replacement claims the first case after lease expiry.
A finalizer completes the second case from the stored intent. The scheduler
test covers killing the cursor transaction before commit and killing the
replacement after commit. Separate cases cover dead-letter persistence and
recovery after ACK, retry release, and dead-letter write failures.

The SIGTERM and timed SIGKILL tests exercise readiness, claim cutoff,
and takeover after natural lease expiry:

```sh
go -C reference/with-scheduler test -race -count=1 -run 'TestPostgresWorker(SIGTERM|TimedKill|DrainTimeout)' ./...
```

## Dead-letter history and replay

`GET /runs/:id/dead-letters` lists a run's failure records for the authenticated
tenant. It returns at most 50 entries, with `next_before` for the next page.
Entries show the job type, task and schedule versions, attempt, safe failure
code and timestamps. The API omits the original payload and error text.

`POST /dead-letters/replay` requires `failed_from` and `failed_to` as RFC 3339
timestamps, a `limit` from 1 to 25, and an explicit `preview` flag. The time
range is inclusive at the start and exclusive at the end, at most seven
days wide. Optional filters are `topic` and `failure_code`. Preview lists
candidates without consuming either quota or an idempotency key.

For an actual replay, set `preview` to false and supply an `Idempotency-Key`.
The tenant can requeue up to 25 runs per UTC minute. Each run can be manually
replayed twice. Replay preserves the run ID and cumulative attempt number,
granting one more execution attempt. A replay also reserves pending run and
payload capacity. Retrying the same command returns the original result.
Unresolved outcomes remain quarantined for reconciliation. Legacy records
without a provable attempt number are retained for inspection.

## Administrative audit

The API uses a configured `SCHEDULER_API_ACTOR` label (default `tenant-api`)
for the authenticated tenant's operations. It generates the request ID on
the server and includes it in the response. Mutating endpoints accept an
optional `X-Change-Reason` of `operator_request`, `maintenance`,
`incident_recovery`, or `correction`. With the header omitted the operation
provides the reason code.

The repository stores control changes in `scheduler_audit` in the same
transaction that updates the run or schedule. The entries contain tenant,
actor, request ID, target, reason, transition, and timestamp. Duplicate
commands do not add audit entries. Inspect this table with an authorized
database role. Queue attempt records remain separate from this operation log.
