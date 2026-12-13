import assert from 'node:assert/strict'
import { execFileSync, spawn, spawnSync } from 'node:child_process'
import { appendFileSync, closeSync, mkdtempSync, openSync, readFileSync, rmSync } from 'node:fs'
import { createServer as createHTTPServer } from 'node:http'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { timingSafeEqual } from 'node:crypto'

export const directory = fileURLToPath(new URL('.', import.meta.url))
export const seconds = () => performance.now() / 1000
export const round = (value, precision = 3) => Number(value.toFixed(precision))

export function localEnvironment() {
  return {
    ...Object.fromEntries(Object.entries(process.env).filter(([key]) =>
      !key.startsWith('PG') && !key.startsWith('SCHEDULER_'))),
    PGGSSENCMODE: 'disable',
  }
}

export const dsn = (port) => 'user=postgres dbname=postgres host=127.0.0.1 port=' + port + ' connect_timeout=2 sslmode=disable'

export function run(command, args, options = {}) {
  return execFileSync(command, args, { encoding: 'utf8', timeout: 60_000, maxBuffer: 16 * 1024 * 1024, ...options }).trim()
}

export function sql(environment, database, query, variables = {}) {
  const args = Object.entries(variables).flatMap(([key, value]) => ['-v', key + '=' + value])
  return run('psql', [database, '-XqAt', '-v', 'ON_ERROR_STOP=1', ...args], {
    env: environment, input: query, stdio: ['pipe', 'pipe', 'pipe'],
  })
}

export function initDatabase(data, env) {
  run('initdb', ['-D', data, '-U', 'postgres', '-A', 'trust', '--no-locale'], { env })
}

export function controlDatabase(data, env, ...args) {
  run('pg_ctl', ['-D', data, '-t', '15', ...args], { env })
}

export function databaseStatus(data, env) {
  const result = spawnSync('pg_ctl', ['-D', data, 'status'], { env, timeout: 5_000 })
  if (result.error) throw result.error
  return result.status
}

export function stopDatabase(data, env) {
  const status = databaseStatus(data, env)
  if (status === 0) controlDatabase(data, env, '-m', 'immediate', '-w', 'stop')
  else assert.ok(status === 3 || status === 4, 'unexpected pg_ctl status ' + status)
}

export function startDatabase(root, data, port, env, cleanup, options = '') {
  cleanup.push(() => stopDatabase(data, env))
  controlDatabase(data, env, '-l', join(root, basename(data) + '.log'), '-o',
    '-p ' + port + " -h 127.0.0.1 -c unix_socket_directories=''" + options, '-w', 'start')
}

export async function listen(server) {
  await new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  return server.address().port
}

export function close(server) {
  return new Promise((resolve) => server.close(() => resolve()))
}

export async function reservePorts(count) {
  const sockets = Array.from({ length: count }, () => createServer())
  try {
    return await Promise.all(sockets.map(listen))
  } finally {
    await Promise.all(sockets.map(close))
  }
}

export async function waitFor(predicate, description, timeout = 25) {
  const deadline = seconds() + timeout
  while (seconds() < deadline) {
    const result = await predicate()
    if (result) return result
    await delay(50)
  }
  throw new Error('timed out waiting for ' + description)
}

export function startRole(binary, role, port, env, cleanup, log) {
  const fd = log ? openSync(log, 'w', 0o600) : 2
  let child
  try {
    child = spawn(binary, ['-role', role, '-addr', '127.0.0.1:' + port], {
      cwd: directory, env, stdio: ['ignore', fd, fd],
    })
  } finally {
    if (log) closeSync(fd)
  }
  const outcome = new Promise((resolve) => {
    child.once('exit', (code, signal) => resolve({ code, signal }))
    child.once('error', (error) => resolve({ error }))
  })
  const running = () => child.pid !== undefined && child.exitCode === null && child.signalCode === null
  const stop = async (signal = 'SIGTERM') => {
    if (running()) {
      child.kill('SIGCONT')
      child.kill(signal)
    }
    const kill = setTimeout(() => child.kill('SIGKILL'), 15_000)
    try {
      const result = await outcome
      if (result.error) throw result.error
      assert.ok(result.code === 0 || (signal === 'SIGKILL' && result.signal === 'SIGKILL'),
        role + ' exited with ' + (result.signal ?? result.code))
    } finally {
      clearTimeout(kill)
    }
  }
  cleanup.push(async () => { if (running()) await stop() })
  return { pid: child.pid, running, stop, signal: (value) => child.kill(value) }
}

export async function fetchJSON(port, path, token, body, {
  expected = null, method, key, timeout = 5_000,
} = {}) {
  const headers = { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' }
  if (key) headers['Idempotency-Key'] = key
  let response
  try {
    response = await fetch('http://127.0.0.1:' + port + path, {
      method: method ?? (body === undefined ? 'GET' : 'POST'),
      headers, body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(timeout), redirect: 'error',
    })
  } catch (error) {
    if (expected === null) return [0, {}]
    throw error
  }
  const result = response.status === 204 ? {} : await response.json()
  if (expected !== null) assert.equal(response.status, expected, path + ' returned ' + response.status)
  return [response.status, result]
}

async function dispose(cleanup) {
  const errors = []
  for (const operation of cleanup.reverse()) {
    try {
      await operation()
    } catch (error) {
      errors.push(error.message)
    }
  }
  if (errors.length) throw new Error(errors.join('\n'))
}

export async function withDrill(prefix, operation) {
  const root = mkdtempSync(join(tmpdir(), prefix))
  const cleanup = []
  let disposal
  function closeDrill() {
    disposal ??= dispose(cleanup).finally(() => rmSync(root, { recursive: true, force: true }))
    return disposal
  }
  async function interrupted(signal) {
    try {
      await closeDrill()
    } catch (error) {
      console.error(error.message)
    } finally {
      process.exit(signal === 'SIGINT' ? 130 : 143)
    }
  }
  process.once('SIGINT', interrupted)
  process.once('SIGTERM', interrupted)
  let failed = false
  try {
    return await operation(root, cleanup)
  } catch (error) {
    failed = true
    throw error
  } finally {
    try {
      await closeDrill()
    } catch (error) {
      if (!failed) throw error
      console.error(error.message)
    } finally {
      process.off('SIGINT', interrupted)
      process.off('SIGTERM', interrupted)
    }
  }
}

export function quote(value) {
  return "'" + value.replaceAll("'", "'\\''") + "'"
}

export function postgresSetting(value) {
  return "'" + value.replaceAll("'", "''") + "'"
}

export async function ioFixture(cleanup) {
  const token = 'local-io-token'
  const expected = Buffer.from('Bearer ' + token)
  const server = createHTTPServer((request, response) => {
    const sent = Buffer.from(request.headers.authorization ?? '')
    if (request.method !== 'POST' || request.url !== '/delay' || sent.length !== expected.length ||
        !timingSafeEqual(sent, expected)) {
      response.writeHead(404).end()
      return
    }
    let body = ''
    request.setEncoding('utf8')
    request.on('data', (part) => {
      if (body.length > 5) return
      body += part.slice(0, 6)
    })
    request.on('end', () => {
      const duration = /^\d{1,5}$/.test(body) ? Number(body) : 0
      if (duration < 1 || duration > 30_000) response.writeHead(400).end()
      else setTimeout(() => response.writeHead(204).end(), duration)
    })
  })
  const port = await listen(server)
  cleanup.push(() => close(server))
  return { SCHEDULER_IO_ENDPOINT: 'http://127.0.0.1:' + port + '/delay', SCHEDULER_IO_TOKEN: token }
}

export async function loadCluster(root, cleanup, { mixed = false, archive, protectedTenants = '' } = {}) {
  const env = localEnvironment()
  const [port, hot, cold] = await reservePorts(3)
  const data = join(root, 'pg')
  const database = dsn(port)
  initDatabase(data, env)
  if (archive) {
    appendFileSync(join(data, 'postgresql.conf'), '\narchive_mode = on\narchive_command = ' +
      postgresSetting('cp %p ' + quote(archive) + '/%f') + '\n')
  }
  startDatabase(root, data, port, env, cleanup, mixed ? ' -c max_connections=200' : '')
  const postmaster = Number(readFileSync(join(data, 'postmaster.pid'), 'utf8').split('\n')[0])
  const ports = { hot, cold }
  Object.assign(env, { SCHEDULER_DATABASE_URL: database, SCHEDULER_API_TOKEN: 'local-load-token' })
  const binary = join(root, 'scheduler')
  run('go', ['build', '-o', binary, '.'], { cwd: directory, env })
  run(binary, ['-role', 'migrate'], { cwd: directory, env })
  const read = (query, variables) => sql(env, database, query, variables)
  read(`
    CREATE FUNCTION baseline_retry_once() RETURNS trigger LANGUAGE plpgsql AS $$
    BEGIN
        IF EXISTS (SELECT 1 FROM scheduled_runs r JOIN mq_tasks q ON q.id = r.id
            WHERE r.id = NEW.run_id AND (r.request_key LIKE 'retry-%' OR r.request_key LIKE 'cert-%-retry-%')
                AND q.execution_attempts = 1) THEN
            RAISE EXCEPTION USING ERRCODE = '40001', MESSAGE = 'baseline transient failure';
        END IF;
        RETURN NEW;
    END $$;
    CREATE TRIGGER baseline_retry_once BEFORE INSERT ON scheduled_results
        FOR EACH ROW EXECUTE FUNCTION baseline_retry_once();
  `)
  const processes = []
  const shortWorkers = []
  function start(role, port = 0, settings = {}) {
    const child = startRole(binary, role, port, { ...env, ...settings }, cleanup,
      join(root, 'service-' + processes.length + '.log'))
    processes.push(child)
    return child
  }
  for (const [tenant, apiPort] of Object.entries(ports)) start('api', apiPort, { SCHEDULER_TENANT: tenant })
  const io = mixed ? await ioFixture(cleanup) : {}
  for (let index = 0; index < 2; index++) {
    start('scheduler')
    shortWorkers.push(start('worker', 0, { SCHEDULER_WORKER_POOL: 'short', SCHEDULER_WORKER_CONCURRENCY: '4',
      SCHEDULER_WORKER_PROTECTED_TENANTS: protectedTenants }))
    start('worker', 0, { SCHEDULER_WORKER_POOL: 'io', SCHEDULER_WORKER_CONCURRENCY: '2', ...io })
  }
  if (mixed) start('worker', 0, { SCHEDULER_WORKER_POOL: 'cpu' })
  start('finalizer')
  const request = (tenant, path, body, expected = 202) =>
    fetchJSON(ports[tenant], path, env.SCHEDULER_API_TOKEN, body, { expected })
  for (const tenant of Object.keys(ports)) {
    await waitFor(async () => (await request(tenant, '/readyz', undefined, null))[0] === 200, tenant + ' API')
  }
  return { env, dsn: database, binary, postmaster, ports, processes, shortWorkers, start, request, sql: read }
}
