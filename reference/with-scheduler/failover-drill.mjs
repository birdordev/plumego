import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createServer } from 'node:http'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import { parseArgs } from 'node:util'
import {
  close, controlDatabase, databaseStatus, directory, dsn, fetchJSON, initDatabase, listen,
  localEnvironment, reservePorts, round, run, seconds, sql, startDatabase, startRole, stopDatabase, waitFor, withDrill,
} from './drill-runtime.mjs'

async function receiver(root, event, stock, token, cleanup) {
  const store = new DatabaseSync(join(root, 'receiver.sqlite'))
  cleanup.push(() => store.close())
  store.exec(
    'CREATE TABLE deliveries (event_id TEXT NOT NULL); CREATE TABLE effects (event_id TEXT PRIMARY KEY);' +
    "CREATE TABLE inventory (sku TEXT PRIMARY KEY, reserved INTEGER NOT NULL); INSERT INTO inventory VALUES ('drill-sku', 0);",
  )
  let received = false
  let acknowledgementsEnabled = false
  let held
  let disconnectTimer
  function disconnect() {
    clearTimeout(disconnectTimer)
    held?.destroy()
    held = undefined
  }
  const server = createServer(async (request, response) => {
    let body = ''
    try {
      request.setEncoding('utf8')
      for await (const chunk of request) {
        body += chunk
        if (body.length > 128 * 1024) {
          response.writeHead(413).end()
          return
        }
      }
      const delivery = JSON.parse(body)
      const id = delivery.id
      if (typeof id !== 'string' || request.headers['idempotency-key'] !== id ||
          request.headers.authorization !== 'Bearer ' + token) {
        response.writeHead(400).end()
        return
      }
      if (id === event) {
        assert.deepEqual(delivery.inventory, { tenant: 'failover-drill', ...stock })
      }
      store.exec('BEGIN')
      let first
      try {
        store.prepare('INSERT INTO deliveries VALUES (?)').run(id)
        first = store.prepare('INSERT OR IGNORE INTO effects VALUES (?)').run(id).changes === 1
        if (id === event && first) {
          store.prepare('UPDATE inventory SET reserved = reserved + ? WHERE sku = ?').run(stock.quantity, stock.sku)
        }
        store.exec('COMMIT')
      } catch (error) {
        store.exec('ROLLBACK')
        throw error
      }
      if (id === event && first) {
        received = true
        held = response
        disconnectTimer = setTimeout(disconnect, 15_000)
      } else response.writeHead(id !== event || acknowledgementsEnabled ? 204 : 503).end()
    } catch {
      response.writeHead(409).end()
    }
  })
  const port = await listen(server)
  cleanup.push(() => close(server), disconnect)
  return {
    port, received: () => received, disconnect,
    allowAcknowledgements: () => { acknowledgementsEnabled = true },
    results: () => ({
      deliveries: store.prepare('SELECT count(*) AS total FROM deliveries WHERE event_id = ?').get(event).total,
      effects: store.prepare('SELECT count(*) AS total FROM effects WHERE event_id = ?').get(event).total,
      reserved: store.prepare('SELECT reserved FROM inventory WHERE sku = ?').get(stock.sku).reserved,
    }),
  }
}

async function drill(root, cleanup, backlog) {
  const env = localEnvironment()
  const [primaryPort, standbyPort, apiPort] = await reservePorts(3)
  const primary = join(root, 'primary')
  const standby = join(root, 'standby')
  const read = (port, query, variables) => sql(env, dsn(port), query, variables)
  function startStandby(node, source, port) {
    run('pg_basebackup', ['-d', dsn(source) + ' application_name=scheduler_drill', '-D', node, '-R', '-X', 'stream', '-c', 'fast'], { env })
    startDatabase(root, node, port, env, cleanup)
  }

  async function enableSync(port) {
    read(port, "ALTER SYSTEM SET synchronous_standby_names = 'FIRST 1 (scheduler_drill)';")
    read(port, "ALTER SYSTEM SET synchronous_commit = 'remote_apply';")
    read(port, 'SELECT pg_reload_conf();')
    await waitFor(() => read(port, `
      SELECT current_setting('synchronous_commit') = 'remote_apply'
        AND EXISTS (SELECT 1 FROM pg_stat_replication
          WHERE application_name = 'scheduler_drill' AND sync_state = 'sync'
            AND state = 'streaming' AND replay_lsn IS NOT NULL);
    `) === 't', 'synchronous standby')
  }
  initDatabase(primary, env)
  startDatabase(root, primary, primaryPort, env, cleanup)
  startStandby(standby, primaryPort, standbyPort)
  await enableSync(primaryPort)

  const binary = join(root, 'scheduler')
  const probe = join(root, 'scheduler-lease-probe')
  run('go', ['build', '-o', binary, '.'], { cwd: directory, env })
  run('go', ['test', '-c', '-o', probe, '.'], { cwd: directory, env })
  Object.assign(env, {
    SCHEDULER_DATABASE_URL: 'user=postgres dbname=postgres sslmode=disable connect_timeout=2 host=127.0.0.1,127.0.0.1 port=' +
      primaryPort + ',' + standbyPort + ' target_session_attrs=read-write',
    SCHEDULER_API_TOKEN: 'local-drill-token', SCHEDULER_TENANT: 'failover-drill',
    SCHEDULER_SYNC_STANDBY: 'scheduler_drill', SCHEDULER_OUTBOX_TOKEN: 'local-receiver-token',
  })
  run(binary, ['-role', 'migrate'], { cwd: directory, env })
  const start = (role, settings) => startRole(binary, role, apiPort, { ...env, ...settings }, cleanup)
  const request = (path, payload, key) => fetchJSON(apiPort, path, env.SCHEDULER_API_TOKEN, payload, { key, timeout: 4_000 })
  async function submit(key, topic = 'demo.record', payload = {}) {
    const [status, body] = await request('/runs', { topic, payload }, key)
    assert.equal(status, 202, 'submission ' + key)
    return body.data.id
  }
  async function state(id) {
    const [status, body] = await request('/runs/' + id)
    return status === 200 ? body.data : {}
  }

  const services = ['api', 'scheduler', 'finalizer'].map((role) => start(role))
  const shortWorker = start('worker', { SCHEDULER_WORKER_POOL: 'short' })
  services.push(shortWorker)
  await waitFor(async () => (await request('/readyz'))[0] === 200, 'API readiness')
  read(primaryPort, "INSERT INTO scheduler_inventory VALUES ('failover-drill','drill-sku',20);")
  const stock = { operation_id: 'drill-order', action: 'reserve', sku: 'drill-sku', quantity: 6 }
  const event = await submit('outbox', 'demo.inventory', stock)
  await waitFor(async () => (await state(event)).queue_status === 'done', 'committed result')
  assert.equal((await request('/schedules', {
    id: 'drill', expression: '@every 2s', time_zone: 'UTC', topic: 'demo.record', payload: {},
  }))[0], 201)
  await waitFor(async () => (await request('/schedules/drill'))[1].data?.last_fired_at, 'first planned instance')
  const io = { SCHEDULER_WORKER_POOL: 'io', SCHEDULER_WORKER_LEASE_DURATION: '5s' }
  const oldWorker = start('worker', io)
  const leased = await submit('leased', 'demo.io', { delay_ms: 4000 })
  await waitFor(async () => (await state(leased)).execution_attempts === 1, 'live execution')
  await oldWorker.stop('SIGKILL')
  const formerLease = read(primaryPort, "SELECT lease_owner FROM mq_tasks WHERE id=:'id';", { id: leased })
  assert.ok(formerLease, 'former worker had no recorded lease')

  const sink = await receiver(root, event, stock, env.SCHEDULER_OUTBOX_TOKEN, cleanup)
  const backlogLSN = read(primaryPort, 'SELECT pg_current_wal_insert_lsn();')
  if (backlog) {
    shortWorker.signal('SIGSTOP')
    cleanup.push(() => { if (shortWorker.running()) shortWorker.signal('SIGCONT') })
    const [status, body] = await request('/runs/batch', {
      runs: Array.from({ length: backlog }, (_, index) => ({
        idempotency_key: 'failover-load-' + index, topic: 'demo.record', payload: {},
      })),
    })
    assert.equal(status, 202, 'failover backlog was not accepted')
    assert.equal(body.data.ids.length, backlog)
  }
  services.push(start('outbox', { SCHEDULER_OUTBOX_URL: 'http://127.0.0.1:' + sink.port + '/events' }))
  await waitFor(sink.received, 'first committed receiver effect', 15)
  const protectedHorizon = (port, horizon) =>
    read(port, "SELECT pg_last_wal_replay_lsn() >= :'horizon'::pg_lsn;", { horizon }) === 't'
  const flushLSN = (port) => read(port, 'SELECT pg_current_wal_flush_lsn();')
  const horizon = flushLSN(primaryPort)
  await waitFor(() => protectedHorizon(standbyPort, horizon), 'candidate protected commit horizon')
  const cut = seconds()
  const elapsed = () => round(seconds() - cut)
  stopDatabase(primary, env)
  assert.equal(databaseStatus(primary, env), 3, 'old writer is not confirmed stopped')
  sink.disconnect()
  const attempt = () => request('/runs', { topic: 'demo.record', payload: {} }, 'during-cut')
  assert.equal((await request('/readyz'))[0], 503)
  assert.equal((await request('/runs/' + event))[0], 503)
  assert.equal((await attempt())[0], 503)

  assert.equal(read(standbyPort, 'SELECT pg_is_in_recovery();'), 't')
  const backlogCount = `
    SELECT count(*) FROM scheduled_runs r JOIN mq_tasks q ON q.id = r.id
    WHERE r.request_key LIKE 'failover-load-%' AND q.status = :'status';
  `
  const pendingAtCut = Number(read(standbyPort, backlogCount, { status: 'queued' }))
  assert.equal(pendingAtCut, backlog, 'acknowledged backlog changed or was lost')
  const planCount = "SELECT count(*) FROM scheduled_runs WHERE schedule_id = 'drill';"
  const plansAtCut = Number(read(standbyPort, planCount))
  controlDatabase(standby, env, '-w', 'promote')
  assert.equal(read(standbyPort, 'SELECT NOT pg_is_in_recovery();'), 't')
  const writerReady = elapsed()
  assert.equal((await request('/readyz'))[0], 503)
  assert.equal((await attempt())[0], 503, 'admission resumed before synchronous protection')

  const rebuilt = join(root, 'rebuilt')
  startStandby(rebuilt, standbyPort, primaryPort)
  assert.equal(read(primaryPort, 'SELECT pg_is_in_recovery();'), 't')
  const write = spawnSync('psql', [dsn(primaryPort), '-XqAt', '-v', 'ON_ERROR_STOP=1', '-v', 'VERBOSITY=verbose',
    '-c', 'UPDATE scheduler_schema SET version = version'], { env, encoding: 'utf8', timeout: 5_000 })
  if (write.error) throw write.error
  assert.ok(write.status !== 0 && write.stderr.includes('25006'), 'returned old endpoint did not reject a write')
  await enableSync(standbyPort)
  const protectedSeconds = elapsed()
  await waitFor(async () => (await request('/readyz'))[0] === 200, 'new API readiness')
  const ready = elapsed()
  if (backlog) shortWorker.signal('SIGCONT')
  assert.equal(read(standbyPort, "SELECT count(*) FROM scheduled_runs WHERE id IN (:'event', :'leased');",
    { event, leased }), '2', 'acknowledged instance lost')
  assert.equal(read(standbyPort, `
    SELECT status, attempts, execution_attempts, lease_owner IS NOT NULL FROM mq_tasks WHERE id = :'id';
  `, { id: leased }), 'leased|1|1|t', 'original claim did not survive promotion')
  assert.equal(read(standbyPort, `
    SELECT o.delivered_at IS NULL, o.lease_token IS NOT NULL, r.run_id IS NOT NULL
    FROM scheduled_outbox o JOIN scheduled_results r USING (run_id) WHERE run_id = :'id';
  `, { id: event }), 't|t|t', 'outbox lease or result did not survive promotion')
  sink.allowAcknowledgements()
  assert.equal(await submit('outbox', 'demo.inventory', stock), event)
  assert.equal((await request('/runs/' + event + '/result'))[0], 200)
  const during = await submit('during-cut')
  const firstConfirmed = elapsed()
  assert.equal(await submit('during-cut'), during)
  services.push(start('worker', io))
  await waitFor(async () => {
    const current = await state(leased)
    return current.queue_status === 'leased' && current.execution_attempts === 2
  }, 'live replacement claim')
  run(probe, ['-test.run=^TestPostgresFailoverRejectsFormerLease$', '-test.timeout=6s'], {
    env: { ...env, PLUMEGO_TEST_FAILOVER_DATABASE_URL: dsn(standbyPort),
      PLUMEGO_TEST_FAILOVER_RUN_ID: leased, PLUMEGO_TEST_FAILOVER_LEASE_OWNER: formerLease },
  })
  const recovered = await waitFor(async () => {
    const current = await state(leased)
    return current.queue_status === 'done' && current
  }, 'recovered leased task')
  const recoveredSeconds = elapsed()
  assert.equal(recovered.claim_attempts, 2)
  assert.equal(recovered.execution_attempts, 2)
  await waitFor(() => read(standbyPort,
    "SELECT delivered_at IS NOT NULL AND lease_token IS NULL FROM scheduled_outbox WHERE run_id = :'id';",
    { id: event }) === 't', 'durable re-delivery acknowledgement')
  const outboxConfirmed = elapsed()
  await waitFor(() => Number(read(standbyPort, planCount)) > plansAtCut, 'schedule advancing after promotion')
  await waitFor(async () => (await state(during)).queue_status === 'done', 'post-promotion write and execution')
  const { deliveries, effects, reserved } = sink.results()
  assert.ok(deliveries >= 2 && effects === 1 && reserved === stock.quantity, 'inventory effect did not reconcile')
  assert.ok(services.every((service) => service.running()), 'a role exited')

  const report = {
    mode: 'local', acknowledged_runs_lost: 0, acknowledged_runs_checked: 2 + backlog,
    api_ready_seconds: ready, writer_ready_seconds: writerReady,
    synchronous_protection_restored_seconds: protectedSeconds, first_new_ack_seconds: firstConfirmed,
    lease_recovered_seconds: recoveredSeconds, outbox_confirmed_seconds: outboxConfirmed, old_endpoint_rejected_write: true,
    old_worker_rejected_write: true, stale_writes_accepted: 0, commit_horizon_verified: true,
    admission_paused_without_sync: true, fully_reconciled_seconds: elapsed(), outbox_deliveries: deliveries,
    duplicate_deliveries: deliveries - 1, receiver_effects: effects, duplicate_effects: effects - 1,
    receiver_reserved_units: reserved, recovered_task_claims: recovered.claim_attempts,
  }
  if (backlog) {
    await waitFor(() => Number(read(standbyPort, backlogCount, { status: 'done' })) === backlog, 'failover backlog drains')
    report.backlog_drained_seconds = elapsed()
    const [p99, interval, wal] = read(standbyPort, `
      SELECT round((1000 * percentile_cont(.99)
          WITHIN GROUP (ORDER BY extract(epoch FROM q.updated_at-r.scheduled_at)))::numeric, 3),
          extract(epoch FROM max(q.updated_at)-min(r.scheduled_at)),
          pg_wal_lsn_diff(pg_current_wal_insert_lsn(), :'lsn'::pg_lsn)::bigint
      FROM scheduled_runs r JOIN mq_tasks q ON q.id = r.id
      WHERE r.request_key LIKE 'failover-load-%';
    `, { lsn: backlogLSN }).split('|').map(Number)
    Object.assign(report, { peak_confirmed_backlog: pendingAtCut, backlog_p99_ms: p99,
      backlog_per_second: round(backlog / interval, 2), cluster_wal_bytes: wal, fully_reconciled_seconds: elapsed() })
  }

  const secondHorizon = flushLSN(standbyPort)
  await waitFor(() => protectedHorizon(primaryPort, secondHorizon), 'second protected commit horizon')
  const secondCut = seconds()
  stopDatabase(standby, env)
  assert.equal(databaseStatus(standby, env), 3, 'second writer was not fenced')
  controlDatabase(rebuilt, env, '-w', 'promote')
  assert.equal(read(primaryPort, 'SELECT NOT pg_is_in_recovery();'), 't')
  assert.equal(read(primaryPort, `
    SELECT count(*) FROM scheduled_runs r JOIN scheduled_results s ON s.run_id=r.id
    WHERE r.id IN (:'old_event',:'old_lease',:'restored');
  `, { old_event: event, old_lease: leased, restored: during }), '3', 'second cut lost acknowledged results')
  assert.equal(read(primaryPort, backlogCount, { status: 'queued' }), '0')
  assert.equal(read(primaryPort, "SELECT available FROM scheduler_inventory WHERE tenant_id='failover-drill' AND sku='drill-sku';"), '14')
  if (backlog) assert.equal(Number(read(primaryPort, backlogCount, { status: 'done' })), backlog)
  assert.equal((await request('/readyz'))[0], 503, 'second cut bypassed the replication admission gate')
  report.second_writer_ready_seconds = round(seconds() - secondCut)
  report.second_cut_results_checked = 3 + backlog
  return report
}

async function main() {
  const { values } = parseArgs({
    options: { backlog: { type: 'string', default: '0' }, help: { type: 'boolean', short: 'h' } },
  })
  if (values.help) {
    console.log('Usage: node failover-drill.mjs [--backlog 0..100]')
    return
  }
  if (!/^[0-9]+$/.test(values.backlog) || Number(values.backlog) > 100) throw new Error('backlog must be between 0 and 100')
  const result = await withDrill('plumego-failover-', (root, cleanup) => drill(root, cleanup, Number(values.backlog)))
  console.log(JSON.stringify(result))
}

try {
  await main()
} catch (error) {
  console.error(error.message)
  process.exitCode = 1
}
