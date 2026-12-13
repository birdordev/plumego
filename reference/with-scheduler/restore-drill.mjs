import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { appendFileSync, existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { parseArgs } from 'node:util'
import {
  directory, dsn, initDatabase, loadCluster, postgresSetting, quote, reservePorts, round, run,
  seconds, sql, startDatabase, waitFor, withDrill,
} from './drill-runtime.mjs'

async function restore(root, cleanup) {
  const archive = join(root, 'archive')
  const backup = join(root, 'restored')
  mkdirSync(archive, { mode: 0o700 })
  const source = await loadCluster(root, cleanup, { archive })
  const [receiverBase, receiverPort, restoredPort, restoredAPI] = await reservePorts(4)
  const receiverData = join(root, 'receiver')
  const receiverDSN = dsn(receiverBase)
  const restoredDSN = dsn(restoredPort)
  initDatabase(receiverData, source.env)
  startDatabase(root, receiverData, receiverBase, source.env, cleanup)
  const delivery = { SCHEDULER_RECEIVER_DATABASE_URL: receiverDSN, SCHEDULER_OUTBOX_TOKEN: 'restore-drill-token' }
  run(source.binary, ['-role', 'receiver-migrate'], { cwd: directory, env: { ...source.env, ...delivery } })
  source.start('receiver', receiverPort, delivery)
  const outbox = { ...delivery, SCHEDULER_OUTBOX_URL: 'http://127.0.0.1:' + receiverPort + '/events' }
  const originalSender = source.start('outbox', 0, outbox)

  async function submit(key, topic, payload, endpoint = 'hot') {
    const [, result] = await source.request(endpoint, '/runs/batch', {
      runs: [{ idempotency_key: key, topic, payload }],
    })
    return result.data.ids[0]
  }
  function stockPayload(operation, quantity) {
    return { operation_id: operation, action: 'reserve', sku: 'sku-1', quantity }
  }
  const state = async (endpoint, id) => (await source.request(endpoint, '/runs/' + id, undefined, 200))[1].data
  const received = (id) => sql(source.env, receiverDSN,
    "SELECT count(*) FROM scheduler_received_events WHERE event_id=:'id';", { id })
  const confirmed = (id) => source.sql("SELECT delivered_at IS NOT NULL FROM scheduled_outbox WHERE run_id=:'id';", { id }) === 't'
  async function stock(key, operation, quantity) {
    const id = await submit(key, 'demo.inventory', stockPayload(operation, quantity))
    await waitFor(async () => (await state('hot', id)).queue_status === 'done', operation + ' terminal')
    await waitFor(() => received(id) === '1', operation + ' receiver effect')
    await waitFor(() => confirmed(id), operation + ' outbox confirmation')
    return id
  }

  const started = seconds()
  run('pg_basebackup', ['-d', source.dsn, '-D', backup, '-X', 'stream', '-c', 'fast'], { env: source.env })
  source.sql("INSERT INTO scheduler_inventory VALUES ('hot','sku-1',25);")
  const prior = await stock('before-restore', 'order-a', 6)
  await source.request('hot', '/schedules', {
    id: 'pitr-plan', expression: '@hourly', time_zone: 'UTC', topic: 'demo.record', payload: {},
  }, 201)
  const cursorQuery = "SELECT next_fire_at FROM schedules WHERE tenant_id='hot' AND id='pitr-plan';"
  const scheduleCursor = source.sql(cursorQuery)
  const claimed = await submit('in-flight-restore', 'demo.io', { delay_ms: 4000 })
  await waitFor(async () => (await state('hot', claimed)).execution_attempts === 1, 'live lease')
  const marker = source.sql("SELECT pg_walfile_name(pg_create_restore_point('scheduler_reconcile'));")
  const after = await stock('after-restore', 'order-b', 4)
  await originalSender.stop()
  source.sql('SELECT pg_switch_wal();')
  await waitFor(() => existsSync(join(archive, marker)), 'WAL containing the named recovery point')
  appendFileSync(join(backup, 'postgresql.conf'),
    '\narchive_mode = off\nrestore_command = ' + postgresSetting('cp ' + quote(archive) + '/%f %p') +
    "\nrecovery_target_name = 'scheduler_reconcile'\nrecovery_target_action = 'promote'\n")
  writeFileSync(join(backup, 'recovery.signal'), '', { mode: 0o600 })
  const restoreStarted = seconds()
  startDatabase(root, backup, restoredPort, source.env, cleanup)
  const read = (query, variables) => sql(source.env, restoredDSN, query, variables)
  await waitFor(() => read('SELECT NOT pg_is_in_recovery();') === 't', 'timeline recovery')
  const restoreSeconds = seconds() - restoreStarted

  assert.equal(read('SELECT version >= 39 FROM scheduler_schema;'), 't', 'schema fell behind')
  assert.equal(read(cursorQuery), scheduleCursor, 'schedule cursor changed during restore')
  assert.equal(read("SELECT status FROM mq_tasks WHERE id=:'id';", { id: claimed }), 'leased', 'restored task lost its lease')
  assert.equal(read(`
    SELECT count(*) FROM scheduled_runs r JOIN scheduled_results s ON s.run_id=r.id
    JOIN scheduled_outbox o ON o.run_id=r.id AND o.delivered_at IS NOT NULL
    WHERE r.id=:'prior';
  `, { prior }), '1', 'prior receipt or outbox confirmation missing')
  assert.equal(read("SELECT count(*) FROM scheduled_runs WHERE id=:'id';", { id: after }), '0', 'target included a later run')
  const balance = "SELECT available FROM scheduler_inventory WHERE tenant_id='hot' AND sku='sku-1';"
  assert.equal(read(balance), '19', 'restored inventory did not match restore time')

  const restored = { SCHEDULER_DATABASE_URL: restoredDSN }
  function reconcile() {
    const result = spawnSync(source.binary, ['-role', 'inventory-reconcile'], {
      cwd: directory, encoding: 'utf8', timeout: 20_000,
      env: { ...source.env, ...delivery, ...restored, SCHEDULER_INVENTORY_TENANT: 'hot', SCHEDULER_INVENTORY_GRACE: '1us' },
    })
    if (result.error) throw result.error
    return [result.status, JSON.parse(result.stdout)]
  }
  const [initialStatus, initial] = reconcile()
  assert.notEqual(initialStatus, 0)
  assert.deepEqual(initial.counts, { matched: 1, source_missing: 1 })
  const receiverStock = "SELECT reserved FROM scheduler_projected_inventory WHERE tenant_id='hot' AND sku='sku-1';"
  assert.equal(sql(source.env, receiverDSN, receiverStock), '10', 'pre-replay business balance changed')

  source.start('api', restoredAPI, { ...restored, SCHEDULER_TENANT: 'hot' })
  source.ports.restored = restoredAPI
  await waitFor(async () => (await source.request('restored', '/readyz', undefined, null))[0] === 200, 'restored API')
  assert.equal(await submit('before-restore', 'demo.inventory', stockPayload('order-a', 6), 'restored'), prior)
  const replayed = await submit('after-restore', 'demo.inventory', stockPayload('order-b', 4), 'restored')
  assert.notEqual(replayed, after)
  assert.equal(await submit('after-restore', 'demo.inventory', stockPayload('order-b', 4), 'restored'), replayed)
  source.start('worker', 0, { ...restored, SCHEDULER_WORKER_POOL: 'short' })
  source.start('finalizer', 0, restored)
  await waitFor(async () => (await state('restored', replayed)).queue_status === 'done', 'replayed business task')
  assert.equal(received(replayed), '0', 'restored sender transmitted before approval')
  assert.equal(read(`
    SELECT count(*) FROM scheduler_inventory_effects e JOIN scheduled_runs r ON r.id=e.run_id
    WHERE r.id=:'id' AND r.request_key='after-restore' AND e.operation_id='order-b'
        AND e.action='reserve' AND e.quantity=4;
  `, { id: replayed }), '1', 'recreated run changed the original business key')
  source.start('outbox', 0, { ...outbox, ...restored })
  await waitFor(() => read("SELECT delivered_at IS NOT NULL FROM scheduled_outbox WHERE run_id=:'id';",
    { id: replayed }) === 't', 'restored replay confirmation')
  assert.equal(sql(source.env, receiverDSN, "SELECT count(*) FROM scheduler_received_events WHERE event_id IN (:'old',:'new');",
    { old: after, new: replayed }), '2', 'receiver did not record both receipts')
  assert.equal(sql(source.env, receiverDSN, receiverStock), '10', 'replay changed the external business balance')
  assert.equal(sql(source.env, receiverDSN, `
    SELECT count(*) FROM scheduler_projected_inventory_effects WHERE tenant_id='hot' AND operation_id='order-b';
  `), '1', 'replay repeated the external business effect')
  const [finalStatus, final] = reconcile()
  assert.equal(finalStatus, 0)
  assert.deepEqual(final.counts, { matched: 2 })
  assert.equal(read(balance), '15', 'restored stock disagrees with the external balance')

  return {
    mode: 'local', restore_seconds: round(restoreSeconds), reconciliation_seconds: round(seconds() - restoreStarted),
    total_seconds: round(seconds() - started), claims_checked: 1, schedule_cursors_checked: 1,
    post_target_effects_detected: 1, duplicate_effects: 0, original_keys_preserved: true,
    unresolved_differences: 0, sender_paused_during_reconciliation: true,
  }
}

async function main() {
  const { values } = parseArgs({ options: { help: { type: 'boolean', short: 'h' } } })
  if (values.help) {
    console.log('Usage: node restore-drill.mjs')
    return
  }
  console.log(JSON.stringify(await withDrill('plumego-restore-', restore)))
}

try {
  await main()
} catch (error) {
  console.error(error.message)
  process.exitCode = 1
}
