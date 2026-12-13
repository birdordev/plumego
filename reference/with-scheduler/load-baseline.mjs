import assert from 'node:assert/strict'
import { arch, cpus, platform, release } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { directory, loadCluster, round, run, seconds, withDrill } from './drill-runtime.mjs'

const SAMPLE = `
    SELECT count(*) FILTER (WHERE q.status = 'done'),
        count(*) FILTER (WHERE q.status IN ('dead','expired','canceled')),
        count(*) FILTER (WHERE (q.status = 'queued' OR (q.status = 'leased' AND q.lease_until <= statement_timestamp()))
            AND q.available_at <= statement_timestamp()
            AND (q.expires_at IS NULL OR q.expires_at > statement_timestamp())
            AND NOT EXISTS (SELECT 1 FROM scheduler_blocked_claims b WHERE b.task_id = q.id)),
        count(*) FILTER (WHERE q.status IN ('queued','leased')),
        (SELECT COALESCE(jsonb_object_agg(kind, n), '{}'::jsonb) FROM (
            SELECT wait_event_type || ':' || wait_event AS kind, count(*) AS n
            FROM pg_stat_activity
            WHERE datname = current_database() AND pid <> pg_backend_pid()
                AND state = 'active' AND wait_event_type IS NOT NULL
            GROUP BY kind
        ) waits)
    FROM scheduled_runs r JOIN mq_tasks q ON q.id = r.id
    WHERE left(r.request_key, length(:'prefix')) = :'prefix'
       OR (left(r.schedule_id, length(:'prefix')) = :'prefix' AND r.scheduled_at = :'fire'::timestamptz);
`

const LATENCY = `
WITH measured AS (
    SELECT r.tenant_id, q.execution_attempts, r.created_at, r.scheduled_at,
        q.updated_at, s.completed_at,
        (SELECT min(execution_started_at) FROM mq_task_attempts WHERE task_id = r.id) AS opened
    FROM scheduled_runs r JOIN mq_tasks q ON q.id = r.id JOIN scheduled_results s ON s.run_id = r.id
    WHERE left(r.request_key, length(:'prefix')) = :'prefix'
       OR (left(r.schedule_id, length(:'prefix')) = :'prefix' AND r.scheduled_at = :'fire'::timestamptz)
), grouped AS (
    SELECT COALESCE(tenant_id, 'all') AS label, count(*) AS completed,
        sum(execution_attempts - 1) AS retries,
        round((1000 * percentile_cont(.99) WITHIN GROUP (ORDER BY extract(epoch FROM (updated_at - scheduled_at))))::numeric, 3) AS due_to_confirm_p99_ms,
        round((1000 * percentile_cont(.99) WITHIN GROUP (ORDER BY extract(epoch FROM (opened - created_at))))::numeric, 3) AS created_to_start_p99_ms,
        round((1000 * percentile_cont(.99) WITHIN GROUP (ORDER BY extract(epoch FROM (completed_at - opened))))::numeric, 3) AS start_to_receipt_p99_ms,
        round((1000 * percentile_cont(.99) WITHIN GROUP (ORDER BY extract(epoch FROM (updated_at - completed_at))))::numeric, 3) AS receipt_to_confirm_p99_ms,
        round((1000 * percentile_cont(.99) WITHIN GROUP (ORDER BY extract(epoch FROM (created_at - scheduled_at))))::numeric, 3) AS creation_lag_p99_ms
    FROM measured GROUP BY GROUPING SETS ((tenant_id), ())
)
SELECT json_object_agg(label, to_jsonb(grouped) - 'label') FROM grouped;
`

function cpuSeconds(value) {
  const [dayOrClock, clock] = value.split('-')
  const days = clock === undefined ? 0 : Number(dayOrClock)
  return (clock ?? dayOrClock).split(':').reduce((sum, part) => sum * 60 + Number(part), 0) + days * 86_400
}

function sampleProcesses(cluster) {
  const workers = new Set(cluster.processes.map(({ pid }) => pid))
  const rows = new Map()
  for (const line of run('ps', ['-axo', 'pid=,ppid=,rss=,time=']).split('\n')) {
    const [pid, parent, rss, cpu] = line.trim().split(/\s+/)
    const app = workers.has(Number(pid))
    if (app || Number(pid) === cluster.postmaster || Number(parent) === cluster.postmaster) {
      rows.set(Number(pid), { rss: Number(rss), cpu: cpuSeconds(cpu), app })
    }
  }
  return rows
}

async function submit(cluster, prefix, tenant, count, topic, payload, rate = 0) {
  const start = seconds()
  for (let base = 0; base < count; base += 16) {
    if (rate) await delay(Math.max(0, (start + base / rate - seconds()) * 1_000))
    const runs = Array.from({ length: Math.min(16, count - base) }, (_, offset) => ({
      idempotency_key: prefix + '-' + (base + offset), topic, payload,
    }))
    const [, response] = await cluster.request(tenant, '/runs/batch', { runs })
    assert.equal(response.data.ids.length, runs.length, 'batch was not fully accepted')
  }
}

async function exercise(cluster, name, count, produce, parameters = {}) {
  const variables = { prefix: name + '-', fire: '2000-01-01 UTC', ...parameters }
  const [walBefore, bytesBefore] = cluster.sql(
    'SELECT pg_current_wal_insert_lsn(), pg_database_size(current_database());',
  ).split('|')
  const initial = sampleProcesses(cluster)
  const last = new Map(initial)
  const peakRSS = [0, 0]
  let peakReady = 0
  let peakPending = 0
  let completedInWindow = 0
  const observedWaits = {}
  let stopAt
  const start = seconds()
  let offered = false
  let producerError
  const producer = Promise.resolve().then(produce).then(() => { offered = true }, (error) => { producerError = error })
  try {
    while (true) {
      const [done, failures, ready, pending, waits] = cluster.sql(SAMPLE, variables).split('|')
      for (const [kind, observed] of Object.entries(JSON.parse(waits))) {
        observedWaits[kind] = (observedWaits[kind] ?? 0) + observed
      }
      assert.equal(Number(failures), 0, name + ' terminal failures')
      peakReady = Math.max(peakReady, Number(ready))
      peakPending = Math.max(peakPending, Number(pending))
      const rss = [0, 0]
      for (const [pid, value] of sampleProcesses(cluster)) {
        last.set(pid, value)
        rss[value.app ? 0 : 1] += value.rss
      }
      for (const index of [0, 1]) peakRSS[index] = Math.max(peakRSS[index], rss[index])
      if (producerError) throw producerError
      if (offered && stopAt === undefined) {
        stopAt = seconds()
        completedInWindow = Number(done)
      }
      if (stopAt !== undefined && Number(done) === count) break
      assert.ok(seconds() - start < 150, name + ': only ' + done + '/' + count + ' completed')
      await delay(50)
    }
  } finally {
    await producer
  }
  const end = seconds()
  const latency = JSON.parse(cluster.sql(LATENCY, variables))
  const [wal, size] = cluster.sql(
    "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), :'lsn'::pg_lsn)::bigint, pg_database_size(current_database());",
    { lsn: walBefore },
  ).split('|').map(Number)
  const cpu = [0, 0]
  for (const [pid, value] of last) cpu[value.app ? 0 : 1] += value.cpu - (initial.get(pid)?.cpu ?? 0)
  return {
    tasks: count, elapsed_s: round(end - start), completed_per_second: round(count / (end - start), 2),
    completed_during_admission_per_second: round(completedInWindow / (stopAt - start), 2),
    drain_after_admission_s: round(Math.max(0, end - stopAt)), peak_sampled_runnable: peakReady,
    peak_sampled_pending: peakPending, app_cpu_s: round(cpu[0]), pg_cpu_s: round(cpu[1]),
    app_peak_rss_kib: peakRSS[0], pg_peak_rss_kib: peakRSS[1], wal_bytes: wal,
    db_growth_bytes: size - Number(bytesBefore), pg_active_wait_observations: observedWaits, latency,
  }
}

async function baseline(root, cleanup, rates) {
  const cluster = await loadCluster(root, cleanup)
  const scenarios = {}
  const shortCount = rates.shortRate * rates.shortSeconds
  scenarios.short = await exercise(cluster, 'short', shortCount, () =>
    submit(cluster, 'short', 'hot', shortCount, 'demo.record', {}, rates.shortRate))
  scenarios.long_io = await exercise(cluster, 'long', rates.longCount, () =>
    submit(cluster, 'long', 'hot', rates.longCount, 'demo.io', { delay_ms: 250 }))
  for (let index = 0; index < rates.stormCount; index++) {
    await cluster.request('hot', '/schedules', {
      id: 'storm-' + index, expression: '@hourly', time_zone: 'UTC', topic: 'demo.record', payload: {},
    }, 201)
  }
  const fire = cluster.sql("SELECT (statement_timestamp() + interval '1 second')::text;")
  scenarios.timer_storm = await exercise(cluster, 'storm', rates.stormCount, () => cluster.sql(
    "UPDATE schedules SET next_fire_at = :'fire'::timestamptz WHERE left(id, 6) = 'storm-';", { fire },
  ), { fire })
  scenarios.hot_tenant = await exercise(cluster, 'hotspot', 352, () => Promise.all([
    submit(cluster, 'hotspot', 'hot', 320, 'demo.record', {}),
    submit(cluster, 'hotspot', 'cold', 32, 'demo.record', {}, 40),
  ]))
  scenarios.retry_storm = await exercise(cluster, 'retry', rates.stormCount, () =>
    submit(cluster, 'retry', 'hot', rates.stormCount, 'demo.record', {}))
  assert.equal(scenarios.retry_storm.latency.all.retries, rates.stormCount, 'retry was not one per instance')
  assert.ok(cluster.processes.every((worker) => worker.running()), 'a workload service exited')
  return {
    host: [platform(), release(), arch()].join('-'), cpu_count: cpus().length,
    postgres: cluster.sql('SHOW server_version;'), go: run('go', ['version']),
    workers: { short: { replicas: 2, slots: 8 }, io: { replicas: 2, slots: 4 } },
    scenarios,
  }
}

async function main() {
  const { values } = parseArgs({
    options: {
      'short-rate': { type: 'string', default: '240' }, 'short-seconds': { type: 'string', default: '5' },
      'long-count': { type: 'string', default: '64' }, 'storm-count': { type: 'string', default: '128' },
      help: { type: 'boolean', short: 'h' },
    },
  })
  if (values.help) {
    console.log('Usage: node load-baseline.mjs [--short-rate N] [--short-seconds N] [--long-count N] [--storm-count N]')
    return
  }
  const [shortRate, shortSeconds, longCount, stormCount] = [
    values['short-rate'], values['short-seconds'], values['long-count'], values['storm-count'],
  ].map((value) => /^[0-9]+$/.test(value) ? Number(value) : NaN)
  assert.ok(shortRate >= 1 && shortRate <= 1500 && shortSeconds >= 1 && shortSeconds <= 30 &&
    shortRate * shortSeconds <= 10000 && longCount >= 4 && longCount <= 1000 && stormCount >= 4 && stormCount <= 500,
  'profile exceeds bounded local fixture sizes')
  const report = await withDrill('plumego-load-', (root, cleanup) =>
    baseline(root, cleanup, { shortRate, shortSeconds, longCount, stormCount }))
  report.failover = JSON.parse(run(process.execPath, [join(directory, 'failover-drill.mjs'), '--backlog', '64'], {
    timeout: 180_000, stdio: ['ignore', 'pipe', 'inherit'],
  }))
  console.log(JSON.stringify(report, null, 2))
}

try {
  await main()
} catch (error) {
  console.error(error.message)
  process.exitCode = 1
}
