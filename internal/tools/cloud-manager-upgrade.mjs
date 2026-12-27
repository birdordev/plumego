import { beginStage, consumerStage, selectCandidate } from './local-module.mjs'
import { createHash, randomBytes } from 'node:crypto'
import { execFileSync, spawn } from 'node:child_process'
import { readFileSync, writeFileSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createServer } from 'node:net'
import { once } from 'node:events'
import { setTimeout as delay } from 'node:timers/promises'
import assert from 'node:assert/strict'

assert.ok(process.argv[2], 'Specify the standalone Cloud Manager repository')
const repo = resolve(process.argv[2])
const root = fileURLToPath(new URL('../../', import.meta.url))
const framework = 'github.com/birdordev/plumego'
const cwd = mkdtempSync(join(tmpdir(), 'plumego-cloud-'))
const { PATH, HOME, USER } = process.env
const env = { PATH, HOME, USER, GOMAXPROCS: process.env.GOMAXPROCS, GOPROXY: process.env.GOPROXY, npm_config_audit: 'false', GOWORK: 'off', AWS_EC2_METADATA_DISABLED: 'true' }
for (const key of ['TMPDIR', 'GOTMPDIR', 'npm_config_offline']) {
  if (process.env[key]) env[key] = process.env[key]
}
if (process.env.PLUMEGO_UPGRADE_ARCHIVE) {
  for (const key of ['GOMODCACHE', 'GOENV', 'GOFLAGS', 'GOTOOLCHAIN', 'GOVCS', 'GONOPROXY', 'GOSUMDB']) {
    env[key] = process.env[key]
  }
}
function run(cmd, ...args) {
  return execFileSync(cmd, args, { cwd, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()
}
const token = randomBytes(32).toString('hex')
async function projectAPI(addr, stage) {
  const url = 'http://' + addr + '/v1/tenants/upgrade-check/projects'
  async function call(method, id) {
    const res = await fetch(url, {
      method, redirect: 'error', signal: AbortSignal.timeout(5000),
      headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
      body: id && JSON.stringify({ id, initial_admin: 'owner' }),
    })
    assert.equal(res.status, id ? 201 : 200, stage + ' authorized ' + method)
    return (await res.json()).data
  }
  const expected = stage === 'baseline' ? [] : ['api-before']
  if (stage === 'rollback') expected.push('api-after')
  async function verify() {
    const page = await call('GET')
    assert.deepEqual(page.items.map(item => item.id).filter(id => id.startsWith('api-')).sort(), [...expected].sort())
  }
  await verify()
  if (stage === 'baseline' || stage === 'candidate') {
    const id = stage === 'baseline' ? 'api-before' : 'api-after'
    assert.equal((await call('POST', id)).created, true)
    expected.push(id)
    await verify()
  }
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
        if (!reject) await projectAPI(addr, stage)
        console.log(stage, ...codes)
        return
      }
    }
    throw new Error(stage + ' probes did not return the expected status')
  } finally {
    child.kill('SIGTERM')
    const timer = setTimeout(() => child.kill('SIGKILL'), 10000)
    try {
      const [code] = await closed
      if (!reject) assert.equal(code, 0, stage + ' shutdown')
    } finally { clearTimeout(timer) }
  }
}
let container
try {
  const commit = process.env.PLUMEGO_UPGRADE_COMMIT || run('git', '-C', repo, 'rev-parse', 'HEAD')
  assert.match(commit, /^[a-f0-9]{40}$/)
  run('git', '-C', repo, 'archive', '-o', cwd + '/source.tar', commit)
  run('tar', '-xf', 'source.tar')
  rmSync(cwd + '/source.tar')
  const mod = JSON.parse(run('go', 'mod', 'edit', '-json'))
  assert.equal(mod.Module.Path, 'with-cloud-manager')
  assert.ok(!mod.Replace?.length)
  const pin = mod.Require.find(r => r.Path === framework).Version
  function sql(statement) {
    return run('docker', 'exec', container, 'psql', '-U', 'postgres', '-v', 'ON_ERROR_STOP=1', '-Atc', statement)
  }
  const record = (stage, finish) => {
    assert.equal(sql("SELECT count(*) FROM cmp_tenants WHERE tenant_id='upgrade-check'"), '1')
    if (stage === 'candidate') {
      sql("INSERT INTO cmp_projects(tenant_id,project_id) VALUES ('upgrade-check','after')")
    }
    if (stage !== 'baseline' && stage !== 'recovery') {
      assert.equal(sql("SELECT project_id FROM cmp_projects WHERE tenant_id='upgrade-check' AND project_id='after'"), 'after')
    }
    const evidence = consumerStage(cwd, stage, pin, commit, 'project-postgres', env)
    finish(evidence)
  }
  console.log({ commit, pin, candidate: run('git', '-C', root, 'rev-parse', 'HEAD') + (process.env.PLUMEGO_UPGRADE_SNAPSHOT ? ' snapshot' : ' + working tree') })
  console.log('Build the console')
  run('make', 'console')
  rmSync(cwd + '/app/handlers/console/web/node_modules', { recursive: true, force: true })
  const baseline = beginStage('baseline')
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
  const digest = createHash('sha256').update(token).digest('hex')
  execFileSync('docker', ['exec', '-i', container, 'psql', '-U', 'postgres', '-v', 'ON_ERROR_STOP=1'], {
    cwd, env, stdio: ['pipe', 'ignore', 'ignore'], input: `
    INSERT INTO cmp_tenants(tenant_id) VALUES ('upgrade-check');
    INSERT INTO cmp_principals(tenant_id,principal_id,kind,issuer,subject) VALUES
      ('upgrade-check','automation','service','fixture','automation'),
      ('upgrade-check','owner','human','https://issuer.example.test','owner');
    INSERT INTO cmp_tenant_administrators(tenant_id,principal_id,active) VALUES ('upgrade-check','automation',true);
    INSERT INTO cmp_service_tokens(token_hash,tenant_id,principal_id,expires_at)
      VALUES (decode('${digest}','hex'),'upgrade-check','automation',now()+interval '30 minutes');`,
  })
  await deploy('baseline', 'baseline')
  record('baseline', baseline)
  const original = readFileSync(cwd + '/go.mod')
  sql('CREATE DATABASE upgrade_backup WITH TEMPLATE postgres')
  const schema = () => run('docker', 'exec', container, 'pg_dump', '--schema-only', '-U', 'postgres', 'postgres')
    .split('\n').filter(line => !line.startsWith('\\')).join('\n')
  const before = schema()
  try {
    const candidate = beginStage('candidate')
    selectCandidate((...args) => run('go', ...args))
    run('go', 'build', '-mod=readonly', '-o', 'candidate', './cmd/cloud-manager')
    run('./candidate', 'migrate')
    assert.ok(before === schema(), 'Schema change requires separate rollback review')
    await deploy('candidate', 'candidate')
    record('candidate', candidate)
    const missing = beginStage('missing-database')
    await deploy('candidate', 'Missing database', true)
    record('missing-database', missing)
    const rollback = beginStage('rollback')
    writeFileSync(cwd + '/go.mod', original)
    await deploy('baseline', 'rollback')
    record('rollback', rollback)
  } catch (error) {
    writeFileSync(cwd + '/go.mod', original)
    env.CLOUD_MANAGER_DATABASE_URL = env.CLOUD_MANAGER_DATABASE_URL.replace('dbname=postgres', 'dbname=upgrade_backup')
    await deploy('baseline', 'recovery')
    throw error
  }
} finally {
  try {
    if (container && run('docker', 'ps', '-q', '--filter', 'id=' + container)) run('docker', 'stop', container)
  } finally {
    rmSync(cwd, { recursive: true, force: true })
  }
}
