import { execFile } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { setTimeout as delay } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { pathToFileURL } from 'node:url'
import { checkLimits, connectionBudget, lanes, localProfile, object, phaseNames, roundedRate, validateProfile } from './capacity-profile.mjs'
import { loadCluster, round, seconds, withDrill } from './drill-runtime.mjs'

const TOPICS_SQL = `
WITH selected AS MATERIALIZED (
    SELECT r.id, r.created_at, r.scheduled_at, r.tenant_id, r.schedule_id, q.status,
        q.updated_at, q.available_at, q.execution_attempts, q.lease_until, q.expires_at,
        CASE WHEN r.request_key IS NULL THEN 'timer'
            ELSE split_part(r.request_key, '-', 3) END AS lane
    FROM scheduled_runs r JOIN mq_tasks q ON q.id = r.id
    WHERE (r.tenant_id = :'hot' OR r.tenant_id = :'cold')
        AND ((r.request_key >= :'prefix' AND r.request_key < :'prefix' || '~')
          OR (r.request_key IS NULL AND r.schedule_id >= :'prefix' AND r.schedule_id < :'prefix' || '~'
              AND r.scheduled_at = NULLIF(:'fire', '')::timestamptz))
)
`

const SNAPSHOT = TOPICS_SQL + `
SELECT COALESCE(json_object_agg(lane, row_to_json(t)), '{}'::json)
FROM (
    SELECT lane, count(*) AS persisted,
        count(*) FILTER (WHERE status = 'done') AS done,
        count(*) FILTER (WHERE status NOT IN ('queued', 'leased', 'done')) AS failed,
        count(*) FILTER (WHERE status IN ('queued', 'leased')) AS pending,
        MAX(1000 * EXTRACT(epoch FROM statement_timestamp() - effective_ready_at))
            FILTER (WHERE effective_ready_at <= statement_timestamp()
                    AND (expires_at IS NULL OR expires_at > statement_timestamp())
                    AND NOT EXISTS (SELECT 1 FROM scheduler_blocked_claims b WHERE b.task_id = ready.id))
            AS oldest_runnable_ms
    FROM (SELECT *, CASE WHEN status = 'queued' THEN available_at
        WHEN status = 'leased' AND lease_until <= statement_timestamp()
            THEN greatest(available_at, lease_until) END AS effective_ready_at FROM selected) ready
    GROUP BY lane
) t;
`

const DETAIL = TOPICS_SQL + `
SELECT COALESCE(json_object_agg(lane, row_to_json(t)), '{}'::json)
FROM (
    SELECT lane,
        count(*) FILTER (WHERE status = 'done' AND updated_at >= :'window_start'::timestamptz
            AND updated_at <= :'window_end'::timestamptz) AS completed_during_offer,
        count(*) FILTER (WHERE status = 'done' AND started_at IS NOT NULL AND completed_at IS NOT NULL)
            AS terminal_samples,
        COALESCE(sum(greatest(execution_attempts - 1, 0)), 0) AS retries,
        count(*) FILTER (WHERE execution_attempts > 1) AS retried_runs,
        round(1000 * (percentile_cont(.99) WITHIN GROUP (
            ORDER BY extract(epoch FROM greatest(started_at - created_at, interval '0'))) FILTER (
                WHERE started_at IS NOT NULL))::numeric, 3) AS queue_p99_ms,
        round(1000 * (percentile_cont(.99) WITHIN GROUP (
            ORDER BY extract(epoch FROM greatest(created_at - scheduled_at -
                scheduler_jitter_milliseconds(tenant_id, schedule_id, :'jitter'::int) * interval '1 millisecond',
                interval '0')))
            FILTER (WHERE lane = 'timer'))::numeric, 3) AS dispatch_p99_ms,
        round(1000 * (percentile_cont(.99) WITHIN GROUP (
            ORDER BY extract(epoch FROM greatest(updated_at - scheduled_at, interval '0')))
            FILTER (WHERE status = 'done'))::numeric, 3) AS terminal_p99_ms
    FROM (
        SELECT s.*, r.completed_at, (SELECT min(a.execution_started_at) FROM scheduler_attempt_history a
            WHERE a.task_id = s.id AND a.execution_started_at IS NOT NULL) AS started_at
        FROM selected s LEFT JOIN scheduled_results r ON r.run_id = s.id
    ) measured GROUP BY lane
) t;
`

const DATABASE_SIGNALS = `
        SELECT json_build_object('wal_bytes', pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '0/0')::bigint,
            'database_bytes', pg_database_size(current_database()),
            'client_connections', (SELECT count(*) FROM pg_stat_activity
                WHERE backend_type='client backend'),
            'archived_rows', (SELECT coalesce(sum(total),0) FROM scheduler_archive_totals),
            'max_connections', current_setting('max_connections')::int,
            'dead_rows', coalesce((SELECT sum(n_dead_tup) FROM pg_stat_user_tables
                WHERE relname IN ('mq_tasks','mq_task_attempts','scheduled_runs','scheduled_outbox')),0),
            'active_waits', coalesce((SELECT json_object_agg(event, n) FROM (
                SELECT wait_event_type || ':' || wait_event AS event, count(*) AS n
                FROM pg_stat_activity WHERE state='active' AND wait_event IS NOT NULL
                AND datname=current_database() AND pid<>pg_backend_pid() GROUP BY 1) waits), '{}'::json),
            'replication_replay_bytes', (SELECT max(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn))
                FROM pg_stat_replication));
`

const sum = (values) => values.reduce((total, count) => total + count, 0)
const accumulate = (counts, row) => {
  for (const [name, count] of Object.entries(row)) counts[name] = (counts[name] ?? 0) + count
}

function setConnectionFields(dsn) {
  if (/^postgres(?:ql)?:\/\//.test(dsn)) {
    const url = new URL(dsn)
    if (url.hash) throw new Error('invalid connection fragment')
    const pairs = [
      ['host', url.hostname.replace(/^\[|\]$/g, '')], ['port', url.port], ['user', url.username],
      ['password', url.password], ['dbname', url.pathname.slice(1)],
    ].filter(([, value]) => value).map(([key, value]) => [key, decodeURIComponent(value)])
    if (url.search) {
      for (const option of url.search.slice(1).split('&')) {
        const split = option.indexOf('=')
        if (split < 1) throw new Error('invalid connection option')
        const decode = (value) => decodeURIComponent(value.replaceAll('+', ' '))
        pairs.push([decode(option.slice(0, split)), decode(option.slice(split + 1))])
      }
    }
    return pairs
  }
  const terms = []
  const tokens = /\s*([a-z_]+)\s*=\s*(?:'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)"|((?:\\.|[^\s'"\\])*))/gy
  const input = dsn.trim()
  let offset = 0
  while (offset < input.length) {
    const term = tokens.exec(input)
    if (!term || (tokens.lastIndex < input.length && !/\s/.test(input[tokens.lastIndex]))) {
      throw new Error('invalid connection term')
    }
    terms.push([term[1], (term[2] ?? term[3] ?? term[4]).replace(/\\(.)/g, '$1')])
    offset = tokens.lastIndex
  }
  return terms
}

export function postgresEnvironment(dsn) {
  const allowed = new Set(['host', 'hostaddr', 'port', 'dbname', 'user', 'password', 'passfile',
    'sslmode', 'sslrootcert', 'sslcert', 'sslkey', 'gssencmode', 'connect_timeout', 'target_session_attrs', 'application_name'])
  try {
    const pairs = setConnectionFields(dsn)
    const params = Object.fromEntries(pairs)
    if (!params.host || !params.dbname || !params.user || pairs.length !== Object.keys(params).length ||
        pairs.some(([key, value]) => !allowed.has(key) || value.includes('\0'))) throw new Error('invalid configuration')
    params.database = params.dbname
    delete params.dbname
    params.connect_timeout ??= '4'
    return { ...Object.fromEntries(Object.entries(params).map(([key, value]) => ['PG' + key.toUpperCase(), value])),
      PGOPTIONS: '-c default_transaction_read_only=on -c statement_timeout=5000' }
  } catch {
    throw new Error('invalid read-only PostgreSQL connection configuration')
  }
}

function query(env, database, sql, variables = {}) {
  const args = Object.entries(variables).flatMap(([key, value]) => ['-v', key + '=' + value])
  return new Promise((resolve, reject) => {
    const child = execFile('psql', [
      ...(database ? [database] : []), '-XqAt', '-v', 'ON_ERROR_STOP=1', '-v', 'VERBOSITY=verbose', ...args,
    ], { env, timeout: 10_000, maxBuffer: 16 * 1024 * 1024 }, (error, stdout, stderr) => {
      if (!error) resolve(stdout.trim())
      else {
        const state = /\b(?:ERROR|FATAL):\s+([A-Z0-9]{5}):/.exec(stderr)?.[1]
        reject(new Error('certification query failed' + (state ? ' (SQLSTATE ' + state + ')' : '')))
      }
    })
    child.stdin.on('error', () => {})
    child.stdin.end(sql)
  })
}

async function request(endpoint, token, path, body, method) {
  let response
  try {
    response = await fetch(endpoint + path, {
      method: method ?? (body === undefined ? 'GET' : 'POST'),
      headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(3000), redirect: 'manual',
    })
  } catch (error) {
    return [error.name === 'TimeoutError' ? 'timeout' : 'transport_error', null]
  }
  return [response.status, await response.json().catch(() => null)]
}

function targetEnvironment(environment = process.env) {
  const tenants = { hot: environment.SCHEDULER_CERT_HOT_TENANT, cold: environment.SCHEDULER_CERT_COLD_TENANT }
  if (!tenants.hot || !tenants.cold || tenants.hot === tenants.cold) throw new Error('certification requires two distinct test tenants')
  const api = new Map()
  for (const group of Object.keys(tenants)) {
    const prefix = 'SCHEDULER_CERT_' + group.toUpperCase()
    const endpoint = environment[prefix + '_URL']?.replace(/\/+$/, '')
    const url = endpoint && URL.canParse(endpoint) && new URL(endpoint)
    if (!url || /[\s\\?#]/.test(endpoint) || /^(https?):\/\/[^/]*@/i.test(endpoint) ||
        !(url.protocol === 'https:' || (url.protocol === 'http:' && ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)))) {
      throw new Error('test API URL must use HTTPS or loopback HTTP without inline credentials')
    }
    const token = environment[prefix + '_TOKEN']
    if (!token) throw new Error('test API tokens must be nonempty')
    api.set(group, [endpoint, token])
  }
  const env = {
    ...Object.fromEntries(Object.entries(environment).filter(([key]) =>
      !key.startsWith('PG') && !key.startsWith('SCHEDULER_CERT_'))),
    ...postgresEnvironment(environment.SCHEDULER_CERT_READ_DSN),
  }
  return {
    tenants,
    request: (group, ...args) => request(...api.get(group), ...args),
    sql: (statement, variables) => query(env, '', statement, variables),
  }
}

function localTarget(cluster) {
  return {
    tenants: { hot: 'hot', cold: 'cold' },
    request: (group, ...args) => request('http://127.0.0.1:' + cluster.ports[group], 'local-load-token', ...args),
    sql: (statement, variables) => query(cluster.env, cluster.dsn, statement, variables),
    write: cluster.sql,
  }
}

function percentile(values) {
  if (!values.length) return null
  return round(values.sort((left, right) => left - right)[Math.ceil(values.length * 0.99) - 1])
}

async function sendBatch(target, lane, base, size, prefix, planned, profile) {
  const [group, topic] = lanes[lane]
  const payload = lane === 'io' ? { delay_ms: profile.io_delay_ms } : { value: 'x'.repeat(profile.payload_bytes) }
  const runs = Array.from({ length: size }, (_, offset) => ({
    idempotency_key: [prefix, lane, base + offset].join('-'), topic, payload,
  }))
  const start = seconds()
  const [status, body] = await target.request(group, '/runs/batch', { runs })
  const ids = body?.data?.ids
  const valid = status === 202 && Array.isArray(ids) && ids.length === size && new Set(ids).size === size &&
    ids.every((id) => typeof id === 'string' && /^[A-Za-z0-9_-]{1,128}$/.test(id))
  return { outcome: valid ? 'accepted' : status === 202 ? 'malformed_202' : String(status),
    size, lateness: 1000 * (start - planned), latency: 1000 * (seconds() - start), ids: valid ? ids : [] }
}

export async function offer(target, lane, rate, prefix, started, duration, profile) {
  const counts = {}
  const lateness = []
  const latency = []
  const accepted = []
  const pending = new Set()
  let failure
  const batch = Math.min(profile.batch, Math.max(1, Math.floor(rate / 10)))
  const total = rate * duration
  for (let base = 0; base < total; base += batch) {
    const planned = started + base / rate
    if (planned > seconds()) await delay((planned - seconds()) * 1000)
    const size = Math.min(batch, total - base)
    if (pending.size >= profile.in_flight) {
      counts.generator_overrun = (counts.generator_overrun ?? 0) + size
      continue
    }
    const work = sendBatch(target, lane, base, size, prefix, planned, profile).then((result) => {
      counts[result.outcome] = (counts[result.outcome] ?? 0) + result.size
      lateness.push(...Array(result.size).fill(result.lateness))
      latency.push(...Array(result.size).fill(result.latency))
      accepted.push(...result.ids)
    }).catch((error) => { failure ??= error }).finally(() => pending.delete(work))
    pending.add(work)
  }
  await Promise.all(pending)
  if (failure) throw failure
  return { counts, offerP99: percentile(lateness), apiP99: percentile(latency), ids: accepted }
}

async function stageTimers(target, prefix, config, names) {
  if (!config.timers) return ['', seconds() + 0.1]
  let fire = new Date(Math.floor((Date.now() + 1000 * Math.max(5, config.timers / 20)) / 1000) * 1000)
  const expression = [fire.getUTCSeconds(), fire.getUTCMinutes(), fire.getUTCHours(), '*', '*', '*'].join(' ')
  for (let index = 0; index < config.timers; index++) {
    const id = prefix + '-timer-' + index
    const [status, body] = await target.request('hot', '/schedules', {
      id, expression, time_zone: 'UTC', topic: 'demo.record', payload: {}, jitter_window_ms: config.jitter_ms,
    })
    if (status !== 201 || !object(body)) throw new Error('schedule ' + index + ': creation HTTP ' + status)
    names.push(id)
  }
  if (target.write) {
    fire = new Date(Date.now() + 1000)
    target.write("UPDATE schedules SET next_fire_at = :'fire'::timestamptz " +
      "WHERE tenant_id=:'hot' AND id >= :'prefix' AND id < :'prefix' || '~';",
    { prefix, hot: target.tenants.hot, fire: fire.toISOString() })
  }
  const untilFire = (fire.getTime() - Date.now()) / 1000
  if (untilFire < 0.2) throw new Error('schedule setup overran the common firing time')
  return [fire.toISOString(), seconds() + untilFire]
}

async function pauseTimers(target, names) {
  let failed = 0
  for (const name of names) {
    const path = '/schedules/' + name
    const [status, body] = await target.request('hot', path)
    if (status !== 200 || !Number.isInteger(body?.data?.version)) {
      failed++
      continue
    }
    const [paused] = await target.request('hot', path, { version: body.data.version, paused: true }, 'PATCH')
    if (paused !== 200) failed++
  }
  return failed
}

const signals = async (target) => JSON.parse(await target.sql(DATABASE_SIGNALS))
const pendingCount = (rows) => sum(Object.values(rows).map((row) => row.pending))

async function missingIDs(target, prefix, tenant, lane, ids) {
  let missing = 0
  for (let index = 0; index < ids.length; index += 1000) {
    missing += Number(await target.sql(
      "SELECT count(*) FROM unnest(string_to_array(:'ids', ',')) AS expected(id) " +
      "WHERE NOT EXISTS (SELECT 1 FROM scheduled_runs r WHERE r.id = expected.id AND r.tenant_id = :'tenant' " +
      "AND r.request_key >= :'prefix' AND r.request_key < :'prefix' || '~');",
      { tenant, prefix: prefix + '-' + lane + '-', ids: ids.slice(index, index + 1000).join(',') },
    ))
  }
  return missing
}

async function inspectPhase(target, phase, config, profile, prefix, fire, started, cluster) {
  const enabled = Object.entries(config.rates).filter(([, rate]) => rate)
  const variables = { prefix, fire, ...target.tenants }
  const oldest = {}
  const waits = {}
  const before = await signals(target)
  const plan = profile.connections
  if (before.max_connections !== plan.database_max) throw new Error('database max_connections differs from the certified profile')
  let peakConnections = before.client_connections
  let peakBacklog = 0
  const windowStart = new Date(Date.now() + (started - seconds()) * 1000)
  const windowEnd = new Date(windowStart.getTime() + config.seconds * 1000)
  let initialWindow = {}
  let lastWindow = {}
  let rows = {}
  let finishedAt
  let maintenance
  let failure
  const deadline = started + config.seconds + profile.drain_seconds
  const completed = new Map()
  const work = enabled.map(([lane, rate]) => offer(target, lane, rate, prefix, started, config.seconds, profile)
    .then((result) => completed.set(lane, result)).catch((error) => { failure ??= error }))
  let details
  let after
  try {
    if (started > seconds()) await delay((started - seconds()) * 1000)
    if (cluster && phase === 'soak') maintenance = cluster.start('archive')
    while (true) {
      const now = seconds()
      rows = JSON.parse(await target.sql(SNAPSHOT, variables))
      peakBacklog = Math.max(peakBacklog, pendingCount(rows))
      for (const [lane, row] of Object.entries(rows)) oldest[lane] = Math.max(oldest[lane] ?? 0, row.oldest_runnable_ms ?? 0)
      if (now <= started + config.seconds) {
        lastWindow = rows
        if (now < started + config.seconds / 2) initialWindow = rows
      }
      if (failure) throw failure
      if (completed.size === enabled.length && now >= started + config.seconds) {
        const accepted = [...completed].map(([lane, result]) => [lane, result.counts.accepted ?? 0])
        if (config.timers) accepted.push(['timer', config.timers])
        if (accepted.every(([lane, count]) => (rows[lane]?.persisted ?? 0) >= count) && pendingCount(rows) === 0) {
          finishedAt = seconds()
          break
        }
      }
      if (now >= deadline) break
      const sample = await signals(target)
      accumulate(waits, sample.active_waits)
      peakConnections = Math.max(peakConnections, sample.client_connections)
      await delay(300)
    }
    await Promise.all(work)
    if (failure) throw failure
    details = JSON.parse(await target.sql(DETAIL, {
      ...variables, window_start: windowStart.toISOString(), window_end: windowEnd.toISOString(), jitter: config.jitter_ms,
    }))
    after = await signals(target)
  } finally {
    await Promise.all(work)
    if (maintenance) await maintenance.stop()
  }

  const database = {
    wal_bytes: after.wal_bytes - before.wal_bytes, database_growth_bytes: after.database_bytes - before.database_bytes,
    dead_rows: after.dead_rows, sampled_waits: waits, replication_replay_bytes: after.replication_replay_bytes,
    connection_budget: connectionBudget(plan), max_connections: plan.database_max, reserved_connections: plan.reserved,
    peak_client_connections: Math.max(peakConnections, after.client_connections),
  }
  const done = sum(Object.values(rows).map((row) => row.done))
  database.wal_bytes_per_completion = done ? round(database.wal_bytes / done, 2) : null
  const measurements = {}
  if (config.timers) completed.set('timer', { counts: { accepted: config.timers }, offerP99: null, apiP99: null, ids: [] })
  for (const lane of [...enabled.map(([name]) => name), ...(config.timers ? ['timer'] : [])]) {
    const { counts, offerP99, apiP99, ids } = completed.get(lane)
    const observed = rows[lane] ?? {}
    const [group, topic] = lanes[lane] ?? ['hot', 'demo.record']
    const offered = sum(Object.values(counts))
    measurements[lane] = {
      ...details[lane], offered, acknowledged: counts.accepted ?? 0, responses: counts, tenant_group: group, task_type: topic,
      api_p99_ms: apiP99, offer_p99_ms: offerP99, oldest_runnable_ms: round(oldest[lane] ?? 0),
      persisted: observed.persisted ?? 0, completed: observed.done ?? 0, failed: observed.failed ?? 0,
      pending: observed.pending ?? 0, rejected_fraction: (counts['429'] ?? 0) / offered,
    }
    if (ids.length) measurements[lane].acknowledged_ids_missing = await missingIDs(target, prefix, target.tenants[group], lane, ids)
  }
  const completedInWindow = sum(Object.values(details).map((row) => row.completed_during_offer))
  return {
    phase, topology: config.topology, offered_seconds: config.seconds, offered_rates: config.rates,
    drain_seconds: finishedAt === undefined ? null : round(finishedAt - started - config.seconds),
    completed_per_second: roundedRate(completedInWindow / config.seconds),
    backlog_growth: pendingCount(lastWindow) - pendingCount(initialWindow), peak_backlog: peakBacklog,
    archived_rows: after.archived_rows - before.archived_rows, database, lanes: measurements,
  }
}

async function certify(target, profile, phases, cluster) {
  const results = []
  for (const phase of phases) {
    if (cluster && phase === 'degraded') await cluster.shortWorkers.at(-1).stop()
    const config = profile.phases[phase]
    const prefix = 'cert-' + randomUUID().replaceAll('-', '').slice(0, 16)
    if (cluster && phase === 'soak') {
      target.write(
        'INSERT INTO mq_tasks (id,topic,tenant_id,priority,status,attempts,max_attempts,available_at,created_at,updated_at) ' +
        "SELECT 'archive-' || i,'demo.record','historical',0,'done',1,5," +
        "statement_timestamp()-interval '100 days', statement_timestamp()-interval '100 days'," +
        "statement_timestamp()-interval '100 days' FROM generate_series(1,512) AS i;",
      )
    }
    const names = []
    try {
      const [fire, started] = await stageTimers(target, prefix, config, names)
      const row = await inspectPhase(target, phase, config, profile, prefix, fire, started, cluster)
      row.prefix = prefix
      row.workload = { io_delay_ms: profile.io_delay_ms, payload_bytes: profile.payload_bytes,
        batch: profile.batch, in_flight: profile.in_flight, timers: config.timers, jitter_ms: config.jitter_ms }
      row.failures = checkLimits(row, config.limits)
      results.push(row)
    } finally {
      if (names.length) {
        const missed = await pauseTimers(target, names)
        if (missed) throw new Error(prefix + ': could not pause ' + missed + ' test plans')
      }
    }
  }
  return results
}

export function summarizeReports(reports) {
  if (new Set(reports.map((report) => report.mode)).size !== 1) {
    throw new Error('local and target reports must be summarized independently')
  }
  const measured = reports.flatMap((report) => report.phases)
  const byPhase = Object.fromEntries(phaseNames.map((phase) =>
    [phase, measured.filter((row) => row.phase === phase && !row.failures.length)]))
  const maximum = (values) => values.length ? Math.max(...values) : null
  return {
    passed: phaseNames.every((phase) => byPhase[phase].length), mode: reports[0].mode,
    highest_passing_sustained_completion_per_second: maximum(
      [...byPhase.sustained, ...byPhase.soak].map((row) => row.completed_per_second)),
    missing_passing_phases: phaseNames.filter((phase) => !byPhase[phase].length),
    passing_bursts: byPhase.burst.map((row) => ({ offered_per_second: sum(Object.values(row.offered_rates)),
      seconds: row.offered_seconds, peak_backlog: row.peak_backlog, drain_seconds: row.drain_seconds })),
    cold_control_terminal_p99_ms: maximum(byPhase.control.map((row) => row.lanes.cold.terminal_p99_ms)),
    cold_terminal_p99_ms_by_phase: Object.fromEntries(phaseNames.map((phase) =>
      [phase, byPhase[phase].map((row) => row.lanes.cold.terminal_p99_ms)])),
    degraded_topologies: byPhase.degraded.map((row) => ({
      topology: row.topology, completed_per_second: row.completed_per_second, drain_seconds: row.drain_seconds,
    })),
  }
}

async function inCluster(prefix, settings, operation) {
  return withDrill(prefix, async (root, cleanup) => {
    const cluster = await loadCluster(root, cleanup, { mixed: true, ...settings })
    return operation(localTarget(cluster), cluster)
  })
}

async function compareHotspot() {
  const profile = localProfile()
  Object.assign(profile, { batch: 16, in_flight: 16, drain_seconds: 45 })
  const burst = profile.phases.burst
  Object.assign(burst, { seconds: 6, rates: { hot: 580, cold: 25, cpu: 15, io: 32, retry: 15 } })
  Object.assign(burst.limits.phase, { max_backlog_growth: 1500, max_drain_seconds: 35 })
  for (const [lane, bounds] of Object.entries(burst.limits.lanes)) {
    if (lane !== 'cold') bounds.max_rejected_fraction = 0.98
  }
  validateProfile(profile)
  const report = {}
  for (const [name, protectedTenants] of [['shared', ''], ['protected', 'cold']]) {
    report[name] = await inCluster('plumego-hotspot-', { protectedTenants }, (target, cluster) => {
      target.write("INSERT INTO scheduler_tenant_ingress (tenant_id,regular_per_second) VALUES ('hot',220); " +
        "INSERT INTO scheduler_execution_budgets (scope,budget_key,max_concurrent) VALUES ('tenant','hot',5);")
      burst.topology = 'local, tenant admission and ' + name + ' claims'
      return certify(target, profile, ['control', 'burst'], cluster)
    })
  }
  return { passed: report.protected.every((row) => !row.failures.length), mode: 'local',
    phases: report.protected, shared_claims_control: report.shared }
}

async function main() {
  const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: { local: { type: 'boolean' }, profile: { type: 'string' }, template: { type: 'boolean' },
      summary: { type: 'string', multiple: true }, hotspot: { type: 'boolean' }, phase: { type: 'string' },
      help: { type: 'boolean', short: 'h' } },
  })
  if (values.help) {
    console.log('Usage: node certify-capacity.mjs (--local | --profile FILE | --template | --summary FILE... | --hotspot) [--phase PHASE]')
    return
  }
  if (['local', 'profile', 'template', 'summary', 'hotspot'].filter((mode) => values[mode]).length !== 1 ||
      (positionals.length && !values.summary)) throw new Error('select one certification mode')
  if (values.phase && !phaseNames.includes(values.phase)) throw new Error('unknown certification phase')
  if (values.profile && !values.phase) throw new Error('target mode requires --phase so each topology can be prepared and verified independently')
  if (values.template) {
    console.log(JSON.stringify(localProfile(), null, 2))
    return
  }
  let report
  if (values.hotspot) report = await compareHotspot()
  else if (values.summary) {
    report = summarizeReports([...values.summary, ...positionals].map((path) => JSON.parse(readFileSync(path, 'utf8'))))
  } else {
    const profile = values.local ? localProfile() : JSON.parse(readFileSync(values.profile, 'utf8'))
    validateProfile(profile)
    const phases = values.phase ? [values.phase] : phaseNames
    const results = values.local ? await inCluster('plumego-cert-', {}, (target, cluster) =>
      certify(target, profile, phases, cluster)) : await certify(targetEnvironment(), profile, phases)
    report = { passed: results.every((row) => !row.failures.length), mode: values.local ? 'local' : 'target', phases: results }
  }
  console.log(JSON.stringify(report, null, 2))
  if (!report.passed) process.exitCode = 1
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    await main()
  } catch (error) {
    console.log(JSON.stringify({ passed: false, error: error instanceof SyntaxError ? 'invalid certification JSON' : error.message }))
    process.exitCode = 1
  }
}
