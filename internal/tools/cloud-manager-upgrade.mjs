import { randomBytes } from 'node:crypto'
import { execFileSync, spawn } from 'node:child_process'
import { writeSync, mkdtempSync, rmSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createServer } from 'node:net'
import { once } from 'node:events'
import { setTimeout as delay } from 'node:timers/promises'
import assert from 'node:assert/strict'

assert.ok(process.argv[2], 'Specify the standalone Cloud Manager repository')
const repo = resolve(process.argv[2])
const root = fileURLToPath(new URL('../../', import.meta.url))
const framework = 'github.com/birdordev/plumego'
const cwd = mkdtempSync('/tmp/plumego-cloud-')
const { PATH, HOME, USER } = process.env
const env = { PATH, HOME, USER, npm_config_audit: 'false', GOWORK: 'off', AWS_EC2_METADATA_DISABLED: 'true' }
function run(cmd, ...args) {
  return execFileSync(cmd, args, { cwd, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()
}
async function deploy(binary, stage, reject = false) {
  const listener = createServer()
  listener.listen(0, '127.0.0.1')
  await once(listener, 'listening')
  const addr = '127.0.0.1:' + listener.address().port
  await new Promise(resolve => listener.close(resolve))
  const child = spawn('./' + binary, ['api'], { cwd, env: { ...env, CLOUD_MANAGER_LISTEN_ADDR: addr,
    CLOUD_MANAGER_DATABASE_URL: env.CLOUD_MANAGER_DATABASE_URL + (reject ? '_missing' : '') },
    stdio: ['ignore', 'ignore', 'inherit'] })
  const closed = once(child, 'close')
  try {
    for (let i = 0; i < 100; i++) {
      await delay(100)
      if (child.exitCode !== null || child.signalCode) {
        assert.ok(reject && child.exitCode > 0, 'API exited unexpectedly')
        console.log(stage, 'Startup rejected')
        return
      }
      const codes = await Promise.all(['healthz', 'readyz'].map(path =>
        fetch('http://' + addr + '/' + path, { signal: AbortSignal.timeout(1000), redirect: 'error' })
          .then(async res => { await res.arrayBuffer(); return res.status }, () => 0)))
      if (codes[0] === 200 && codes[1] === (reject ? 503 : 200)) {
        console.log(stage, ...codes)
        return
      }
    }
    throw new Error(stage + ' probes did not return the expected status')
  } finally {
    child.kill('SIGTERM')
    const timer = setTimeout(() => child.kill('SIGKILL'), 10000)
    try { await closed } finally { clearTimeout(timer) }
  }
}
let container
try {
  const commit = process.env.PLUMEGO_UPGRADE_COMMIT || run('git', '-C', repo, 'rev-parse', 'HEAD')
  assert.match(commit, /^[a-f0-9]{40}$/)
  run('git', '-C', repo, 'archive', '-o', cwd + '/source.tar', commit)
  run('tar', '-xf', 'source.tar')
  const mod = JSON.parse(run('go', 'mod', 'edit', '-json'))
  assert.equal(mod.Module.Path, 'with-cloud-manager')
  assert.ok(!mod.Replace?.length)
  const pin = mod.Require.find(r => r.Path === framework).Version
  function sql(statement) {
    return run('docker', 'exec', container, 'psql', '-U', 'postgres', '-v', 'ON_ERROR_STOP=1', '-Atc', statement)
  }
  const record = stage => {
    if (stage === 'baseline') {
      sql("INSERT INTO cmp_tenants(tenant_id) VALUES ('upgrade-check')")
    }
    assert.equal(sql("SELECT count(*) FROM cmp_tenants WHERE tenant_id='upgrade-check'"), '1')
    if (stage === 'candidate') {
      sql("INSERT INTO cmp_projects(tenant_id,project_id) VALUES ('upgrade-check','after')")
    }
    if (stage !== 'baseline') {
      assert.equal(sql("SELECT project_id FROM cmp_projects WHERE tenant_id='upgrade-check'"), 'after')
    }
    if (process.env.PLUMEGO_UPGRADE_FD === '3') writeSync(3, JSON.stringify({ stage, pin, data: 'project-postgres' }) + '\n')
  }
  console.log({ commit, pin, candidate: run('git', '-C', root, 'rev-parse', 'HEAD') + (process.env.PLUMEGO_UPGRADE_SNAPSHOT ? ' snapshot' : ' + working tree') })
  console.log('Build the console')
  run('make', 'console')
  console.log('Build the pinned version')
  run('go', 'build', '-mod=readonly', '-o', 'baseline', './cmd/cloud-manager')
  console.log('Check the temporary database')
  env.POSTGRES_PASSWORD = randomBytes(32).toString('hex')
  container = run('docker', 'run', '--rm', '--pull=never', '-d', '-e', 'POSTGRES_PASSWORD',
    '--tmpfs', '/var/lib/postgresql/data:size=512m', '--tmpfs', '/var/run/postgresql', '--tmpfs', '/tmp',
    '-p', '127.0.0.1::5432', 'postgres:17-alpine')
  const port = run('docker', 'port', container, '5432/tcp').match(/^127\.0\.0\.1:(\d+)$/)[1]
  run('docker', 'exec', container, 'sh', '-ec',
    'for i in $(seq 1 60); do pg_isready -h 127.0.0.1 -U postgres && exit 0; sleep 1; done; exit 1')
  env.CLOUD_MANAGER_DATABASE_URL = 'host=127.0.0.1 port=' + port + ' user=postgres password=' +
    env.POSTGRES_PASSWORD + ' sslmode=disable dbname=postgres'
  delete env.POSTGRES_PASSWORD
  run('./baseline', 'migrate')
  await deploy('baseline', pin)
  record('baseline')
  try {
    run('go', 'mod', 'edit', '-replace=' + framework + '=' + (process.env.PLUMEGO_UPGRADE_SNAPSHOT || root))
    run('go', 'build', '-mod=readonly', '-o', 'candidate', './cmd/cloud-manager')
    run('./candidate', 'migrate')
    await deploy('candidate', 'Candidate')
    record('candidate')
    await deploy('candidate', 'Missing database', true)
    record('missing-database')
  } finally {
    await deploy('baseline', 'Rollback')
    record('rollback')
  }
} finally {
  try {
    if (container && run('docker', 'ps', '-q', '--filter', 'id=' + container)) run('docker', 'stop', container)
  } finally {
    rmSync(cwd, { recursive: true, force: true })
  }
}
