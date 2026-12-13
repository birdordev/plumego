import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { parseArgs } from 'node:util'

async function allocateAddress() {
  const server = createServer()
  await new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = '127.0.0.1:' + server.address().port
  await new Promise((resolve, reject) => server.close((error) => error ? reject(error) : resolve()))
  return address
}

async function waitFor(predicate) {
  const deadline = performance.now() + 10_000
  while (performance.now() < deadline) {
    const value = await predicate()
    if (value) return value
    await sleep(50)
  }
  throw new Error('scheduler smoke check timed out')
}

function childProcess(binary, args, cwd, env) {
  const child = spawn(binary, args, { cwd, env, stdio: ['ignore', 2, 2] })
  const outcome = new Promise((resolve) => {
    child.once('exit', (code, signal) => resolve({ code, signal }))
    child.once('error', (error) => resolve({ error }))
  })
  return {
    running: () => child.pid !== undefined && child.exitCode === null && child.signalCode === null,
    async stop() {
      if (this.running()) child.kill('SIGTERM')
      const timer = setTimeout(() => child.kill('SIGKILL'), 15_000)
      try {
        const result = await outcome
        if (result.error) throw result.error
        assert.equal(result.code, 0, args.join(' ') + ' exited with ' + (result.signal ?? result.code))
      } finally {
        clearTimeout(timer)
      }
    },
  }
}

async function exercise(start, request, address, setAddress) {
  const api = start('api')
  await waitFor(async () => (await request('/readyz')).status === 200)
  assert.equal((await request('/runs', {}, { authenticated: false })).status, 401)
  const payload = { topic: 'demo.record', payload: { message: 'smoke' } }
  const submission = { key: 'smoke-request' }
  const initial = await request('/runs', payload, submission)
  assert.equal(initial.status, 202)
  const uri = initial.location
  assert.ok(uri)
  assert.equal((await request('/runs', payload, submission)).location, uri)
  assert.equal((await request('/runs', { ...payload, payload: {} }, submission)).status, 409)
  assert.equal((await request('/runs/unknown')).status, 404)
  const canceled = await request('/runs', { ...payload, run_at: '2099-01-01T00:00:00Z' }, { key: 'smoke-cancel' })
  assert.equal(canceled.status, 202)
  assert.equal((await request(canceled.location + '/cancel', {})).status, 204)
  assert.equal((await request(canceled.location)).data.queue_status, 'canceled')

  const schedule = { ...payload, id: 'smoke-cron', expression: '@every 1s', time_zone: 'UTC' }
  assert.equal((await request('/schedules', schedule)).status, 201)
  const route = '/schedules/smoke-cron'
  const manual = { key: 'manual-once' }
  const trigger = await request(route + '/trigger', {}, manual)
  assert.equal(trigger.status, 202)
  const replacement = { ...schedule, payload: { message: 'updated' }, version: 1 }
  assert.equal((await request(route, replacement, { method: 'PUT' })).status, 200)
  assert.equal((await request(route, replacement, { method: 'PUT' })).status, 409)
  assert.equal((await request(route + '/trigger', {}, manual)).location, trigger.location)
  const manualRun = (await request(trigger.location)).data
  assert.equal(manualRun.manual_trigger, true)
  assert.equal(manualRun.schedule_version, 1)
  const firstScheduler = start('scheduler')
  start('finalizer')
  const oldWorker = start('worker', { versions: '1' })
  const oldReplica = start('worker', { versions: '1' })
  start('outbox')

  async function completed(run = uri) {
    const { status, data } = await request(run)
    return status === 200 && data.queue_status === 'done' && data.result_ready
  }
  await waitFor(completed)
  assert.equal((await request(uri + '/cancel', {})).status, 409)
  const firstPage = await request('/runs?limit=1')
  assert.equal(firstPage.status, 200)
  assert.equal(firstPage.data.items.length, 1)
  const nextPage = await request('/runs?limit=1&cursor=' + encodeURIComponent(firstPage.data.next_cursor))
  assert.equal(nextPage.status, 200)
  assert.equal(nextPage.data.items.length, 1)
  assert.equal((await request('/runs?limit=101')).status, 400)

  async function lastFire() {
    const { status, data } = await request(route)
    return status === 200 && data.last_fired_at
  }
  await waitFor(lastFire)
  await firstScheduler.stop()
  assert.equal((await request(route, { paused: true, version: 2 }, { method: 'PATCH' })).status, 200)
  assert.equal((await request(route, { paused: false, version: 1 }, { method: 'PATCH' })).status, 409)
  const beforeRestart = await waitFor(lastFire)
  const replica = start('scheduler')
  const replacementScheduler = start('scheduler')
  await sleep(1_200)
  assert.equal(await lastFire(), beforeRestart)
  assert.equal((await request(route, { paused: false, version: 3 }, { method: 'PATCH' })).status, 200)
  async function firedSince(previous) {
    const current = await lastFire()
    return current && current !== previous
  }
  await waitFor(() => firedSince(beforeRestart))
  await replica.stop()
  const beforeTakeover = await lastFire()
  await waitFor(() => firedSince(beforeTakeover))
  assert.ok(await completed())

  const newAddress = await allocateAddress()
  assert.notEqual(newAddress, address)
  start('api', { listen: newAddress })
  await waitFor(async () => (await request('/readyz', undefined, { listen: newAddress })).status === 200)
  assert.equal((await request('/runs', payload, { ...submission, listen: newAddress })).location, uri)
  await api.stop()
  setAddress(newAddress)
  assert.ok(await completed())

  async function submit(version, key) {
    const result = await request('/runs', { ...payload, task_version: version }, { key })
    assert.equal(result.status, 202)
    return result.location
  }
  const newRun = await submit(2, 'worker-rollout-new-version')
  const probe = await submit(1, 'worker-rollout-legacy-before-replacement')
  await waitFor(() => completed(probe))
  assert.equal((await request(newRun)).data.queue_status, 'queued')
  const upgraded = start('worker', { versions: '1,2' })
  await waitFor(() => completed(newRun))
  await oldWorker.stop()
  await oldReplica.stop()
  const legacy = await submit(1, 'worker-rollout-legacy-after-replacement')
  const current = await submit(2, 'worker-rollout-current-after-replacement')
  await waitFor(async () => await completed(legacy) && await completed(current))
  await upgraded.stop()
  const heldKey = 'worker-rollback-retained-version'
  const held = await submit(2, heldKey)
  const rolledBack = start('worker', { versions: '1' })
  const fallback = await submit(1, 'worker-rollback-legacy')
  await waitFor(() => completed(fallback))
  assert.equal((await request(held)).data.queue_status, 'queued')
  assert.equal(await submit(2, heldKey), held)
  assert.equal((await request('/runs', { ...payload, task_version: 1 }, { key: heldKey })).status, 409)
  assert.equal((await request(route + '/trigger', {}, manual)).location, trigger.location)
  start('worker', { versions: '2' })
  await waitFor(() => completed(held))
  assert.ok(rolledBack.running())
  assert.ok(replacementScheduler.running())
  assert.equal((await request('/readyz')).status, 200)
}

async function main() {
  const { values } = parseArgs({ options: { json: { type: 'boolean' }, help: { type: 'boolean', short: 'h' } } })
  if (values.help) {
    console.log('Usage: node smoke.mjs [--json]')
    return
  }
  const dsn = process.env.PLUMEGO_TEST_POSTGRES_DSN
  if (!dsn) throw new Error('set PLUMEGO_TEST_POSTGRES_DSN to a disposable PostgreSQL database')

  const cwd = fileURLToPath(new URL('.', import.meta.url))
  const work = mkdtempSync(join(tmpdir(), 'plumego-scheduler-smoke-'))
  const binary = join(work, 'scheduler')
  const env = {
    ...process.env,
    SCHEDULER_DATABASE_URL: dsn,
    SCHEDULER_API_TOKEN: 'local-smoke-token',
    SCHEDULER_TENANT: 'smoke-tenant',
  }
  const children = []
  try {
    execFileSync('go', ['build', '-o', binary, '.'], { cwd, env, stdio: ['ignore', 2, 2] })
    for (let index = 0; index < 2; index++) {
      execFileSync(binary, ['-role', 'migrate'], { cwd, env, stdio: ['ignore', 2, 2] })
    }
    let address = await allocateAddress()
    function start(role, { listen = address, versions } = {}) {
      const settings = versions ? { SCHEDULER_WORKER_POOL: 'short', SCHEDULER_WORKER_TASK_VERSIONS: versions } : {}
      const child = childProcess(binary, ['-role', role, '-addr', listen], cwd, { ...env, ...settings })
      children.push(child)
      return child
    }
    async function request(path, payload, { key, authenticated = true, method, listen = address } = {}) {
      const headers = { 'Content-Type': 'application/json' }
      if (authenticated) headers.Authorization = 'Bearer ' + env.SCHEDULER_API_TOKEN
      if (key) headers['Idempotency-Key'] = key
      let response
      try {
        response = await fetch('http://' + listen + path, {
          method: method ?? (payload === undefined ? 'GET' : 'POST'),
          headers,
          body: payload === undefined ? undefined : JSON.stringify(payload),
          signal: AbortSignal.timeout(1_000),
          redirect: 'error',
        })
      } catch {
        return { status: 0 }
      }
      const body = response.status === 204 ? {} : await response.json()
      return { status: response.status, location: response.headers.get('Location'), data: body.data }
    }
    await exercise(start, request, address, (next) => { address = next })
  } finally {
    const failures = []
    for (const child of children.reverse()) {
      try {
        await child.stop()
      } catch (error) {
        failures.push(error.message)
      }
    }
    rmSync(work, { recursive: true, force: true })
    if (failures.length) throw new Error(failures.join('\n'))
  }
  if (values.json) {
    console.log(JSON.stringify({
      mode: 'local',
      in_flight_runs_checked: 1,
      run_ids_preserved: true,
      task_versions_preserved: true,
      idempotency_preserved: true,
      compatible_workers_drained: true,
    }))
  } else {
    console.log('migration, API replica handoff, scheduler takeover, and versioned Worker rollout and rollback passed')
  }
}

try {
  await main()
} catch (error) {
  console.error(error.message)
  process.exitCode = 1
}
