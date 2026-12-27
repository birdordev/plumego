import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

import { workspace } from './upgrade-workspace.mjs'
import { cleanHead, localProxy, revision, verifyInventory, verifySelection } from './local-module.mjs'

const matrix = process.argv[2] === '--matrix'
const candidate = matrix ? cleanHead() : undefined
const source = fileURLToPath(new URL('../../cmd/plumego/', import.meta.url))
// The CLI searches every parent of its working directory for a framework checkout.
// A project below the repository would silently exercise a local replacement.
const work = matrix ? workspace('templates', 1024, tmpdir()) : null
const root = work?.dir ?? mkdtempSync(join(tmpdir(), 'plumego-consumer-'))
const binary = process.argv[2] === '--binary'
const cli = binary ? resolve(process.argv[3] || '') : join(root, 'plumego')
const env = { ...process.env, ...work?.env, GOWORK: 'off', GOBIN: root }
function run(cwd, name, ...args) {
  return execFileSync(name, args, { cwd, env, encoding: 'utf8', timeout: 180000 })
}
function command(cwd, ...args) {
  return JSON.parse(run(cwd, cli, '--format', 'json', ...args)).data
}

function handoff(cwd) {
  const sql = fileURLToPath(new URL('../../reference/with-sql/', import.meta.url))
  const driver = readFileSync(join(sql, 'go.mod'), 'utf8').match(/modernc.org\/sqlite (v\S+)/)[1]
  run(cwd, 'go', 'mod', 'edit', '-require=modernc.org/sqlite@' + driver)
  const dest = join(cwd, 'internal/orders')
  mkdirSync(dest)
  for (const step of ['orders', 'cancel']) {
    const bundle = command(cwd, 'agents', 'bundle', '--module', 'app', '--task', 'http_endpoint')
    assert.ok(JSON.stringify(bundle).includes('internal/app/routes.go'))
    for (const suffix of ['.go', '_test.go']) {
      const file = step + suffix
      const code = readFileSync(join(sql, 'internal/orders', file), 'utf8')
      writeFileSync(join(dest, file), code.replace('with-sql/internal/orders', 'sample/internal/orders'))
    }
    run(cwd, 'go', 'mod', 'tidy')
    if (step === 'orders') verifyMissingTest(cwd, dest)
    run(cwd, 'go', 'test', '-race', '-count=1', './internal/orders')
    command(cwd, 'agents', 'validate-diff')
    run(cwd, 'git', 'add', '.')
    run(cwd, 'git', '-c', 'user.email=smoke@example.invalid', '-c', 'user.name=Smoke', 'commit', '-qm', step)
  }
}

// Check for deleted project tests independently and undo the mutation before committing.
function verifyMissingTest(cwd, dest) {
  const test = join(dest, 'orders_test.go')
  const grader = join(root, 'acceptance_test.go')
  const suite = join(cwd, 'acceptance')
  const file = join(dest, 'orders.go')
  const original = readFileSync(file, 'utf8')
  renameSync(test, grader)
  try {
    mkdirSync(suite)
    writeFileSync(join(suite, 'acceptance_test.go'), readFileSync(grader))
    const grade = () => run(cwd, 'go', 'test', '-v', '-count=1', './acceptance')
    assert.match(grade(), /PASS: TestOrderQuery/)
    writeFileSync(file, original.replace('/orgs/:org/orders/:id', '/wrong/:org/orders/:id'))
    assert.throws(grade, err => err.status === 1 && err.stdout.includes('FAIL: TestOrderQuery'))
  } finally {
    writeFileSync(file, original)
    renameSync(grader, test)
    rmSync(suite, { recursive: true, force: true })
  }
}

async function measureStartup() {
  const samples = []
  for (let i = 0; i < 5; i++) {
    const name = 'trial' + i
    const cwd = join(root, name)
    const start = performance.now()
    command(root, 'new', name)
    run(cwd, 'go', 'mod', 'tidy')
    run(cwd, 'make', 'gates')
    const ready = await probe(cwd)
    samples.push(Math.round(ready - start))
  }
  console.log(JSON.stringify({ samples, medianMs: samples.toSorted((a, b) => a - b)[2] }))
}

const greet = '/api/v1/greet?name=smoke'
const probes = {
  canonical: greet, minimal: greet, fullstack: greet, microservice: greet,
  api: '/api/users', 'rest-api': '/api/users', gateway: '/edge',
  'tenant-api': '/api/models', 'ai-service': '/ai/demo',
  realtime: '/realtime/metrics', 'ops-service': '/ops/admin',
}
function checkInventory() {
  const code = readFileSync(join(source, 'commands/new.go'), 'utf8')
  const list = code.match(/var newProjectTemplates = \[\]string\{([^}]+)\}/)
  assert.ok(list, 'Cannot read the CLI template inventory')
  const templates = [...list[1].matchAll(/"([^"]+)"/g)].map(m => m[1])
  verifyInventory(templates, probes)
}
async function request(addr, template) {
  const headers = {}
  if (template === 'tenant-api') headers['X-Tenant-ID'] = 'tenant-a'
  if (template === 'ops-service') headers.Authorization = 'Bearer smoke-local'
  const response = await fetch('http://' + addr + probes[template], { headers, signal: AbortSignal.timeout(5000) })
  const body = await response.json()
  assert.equal(response.status, 200, template + ' ' + probes[template] + ' ' + JSON.stringify(body))
  const data = body.data ?? body
  if (probes[template] === greet) assert.equal(data.message, 'hello, smoke')
  if (template === 'tenant-api') assert.equal(data.tenant_id, 'tenant-a')
  if (template === 'ai-service') assert.equal(data.model, 'mock-model')
  if (template === 'ops-service') assert.equal(data.admin_routes, 'protected')
  if (template === 'gateway') assert.equal(data.service, 'sample')
  assert.ok(data && typeof data === 'object')
}

async function probe(cwd, template = 'canonical', stages = [], row = {}) {
  row.phase = 'ready'
  const socket = createServer()
  socket.listen(0, '127.0.0.1')
  await once(socket, 'listening')
  const addr = '127.0.0.1:' + socket.address().port
  await new Promise(resolve => socket.close(resolve))
  const app = spawn(join(cwd, 'bin/app'), [], { cwd, env: { ...env, APP_ADDR: addr, OPS_TOKEN: 'smoke-local' }, stdio: 'ignore' })
  const closed = once(app, 'close')
  let failed = false
  try {
    for (let i = 0; i < 60; i++) {
      if (app.exitCode !== null) throw Error('application exited before becoming ready')
      try {
        for (const path of ['/healthz', '/readyz']) {
          const response = await fetch('http://' + addr + path, { signal: AbortSignal.timeout(1000) })
          assert.equal(response.status, 200)
          await response.json()
        }
        const ready = performance.now()
        stages.push('ready')
        row.phase = 'request'
        await request(addr, template)
        stages.push('request')
        return ready
      } catch (err) {
        if (err.cause?.code !== 'ECONNREFUSED') throw err
        await delay(100)
      }
    }
    throw Error('application did not start')
  } catch (error) {
    failed = true
    throw error
  } finally {
    if (!failed) row.phase = 'shutdown'
    app.kill('SIGTERM')
    const deadline = setTimeout(() => app.kill('SIGKILL'), 5000)
    try {
      const [code] = await closed
      row.shutdown = code === 0 ? 'clean' : 'failed'
      if (!failed) assert.equal(code, 0)
      if (code === 0) stages.push('shutdown')
    } catch (error) {
      if (!failed) throw error
    } finally {
      clearTimeout(deadline)
    }
  }
}

try {
  checkInventory()
  const measure = process.argv[2] === '--measure'
  const tag = measure || binary || matrix ? undefined : process.argv[2]
  if (binary) {
    assert.ok(process.argv[4], 'A candidate version is required')
    assert.equal(command(root, 'version').version, process.argv[4])
  } else if (tag) {
    env.GOMODCACHE = join(root, 'modules')
    env.GOFLAGS = `${env.GOFLAGS || ''} -modcacherw`.trim()
    const installStart = performance.now()
    run(root, 'go', 'install', 'github.com/birdordev/plumego/cmd/plumego@' + tag)
    console.log(JSON.stringify({ installMs: Math.round(performance.now() - installStart) }))
    const meta = run(root, 'go', 'version', '-m', cli)
    const installed = meta.split('\n').find(line => line.startsWith('\tmod\tgithub.com/birdordev/plumego/cmd/plumego\t'))
    assert.ok(installed)
    console.log(installed)
    const expected = tag === 'latest' ? process.argv[3] : tag
    if (expected) assert.equal(installed.split('\t')[3], expected)
  } else {
    run(source, 'go', 'build', '-o', cli, '.')
  }
  const pin = readFileSync(join(source, 'go.mod'), 'utf8').match(/github.com\/birdordev\/plumego (v\S+)/)[1]
  if (measure) await measureStartup()
  if (!measure) {
    const version = command(root, 'version')
    const cliSHA256 = createHash('sha256').update(readFileSync(cli)).digest('hex')
    const failures = []
    const cases = [{ pin, scenario: 'pin' }]
    if (matrix) {
      const build = run(root, 'go', 'version', '-m', cli)
      assert.ok(build.includes('vcs.revision=' + candidate) && build.includes('vcs.modified=false'))
      const proxy = localProxy(root)
      Object.assign(env, proxy.env, { GOBIN: root })
      cases[0].framework = revision(pin.split('-').at(-1))
      cases.push({ pin: proxy.publish(candidate), scenario: 'archive', framework: candidate })
    }
    if (matrix) assert.equal(Object.keys(probes).length, 11, 'Review the dual-version template denominator')
    for (const { pin, scenario, framework } of cases) for (const template of Object.keys(probes)) {
      const started = performance.now()
      const row = { template, pin, cli: version.version, commit: candidate ?? version.git_commit, cliSHA256, scenario, framework,
        platform: version.platform, go: version.go_version, request: probes[template], stages: [] }
      try {
        const result = await exercise(row)
        delete row.phase
        console.log(JSON.stringify({ ...row, ...result, shutdown: 'clean', passed: true, status: 'passed' }))
      } catch (error) {
        failures.push(matrix ? scenario + '/' + template : template)
        row.firstFailure = row.phase
        console.error(JSON.stringify({ ...row, passed: false, status: error.code === 'ENOENT' ? 'blocked' : 'failed', totalMs: Math.round(performance.now() - started) }))
        console.error(error.message)
      } finally {
        rmSync(join(root, 'sample'), { recursive: true, force: true })
        rmSync(join(root, template), { recursive: true, force: true })
      }
    }
    if (matrix) {
      assert.equal(cleanHead(), candidate)
      assert.equal(createHash('sha256').update(readFileSync(cli)).digest('hex'), cliSHA256)
    }
    console.log(JSON.stringify({ total: cases.length * Object.keys(probes).length, failures, cliSHA256, commit: candidate }))
    if (failures.length) process.exitCode = 1
  }
} finally {
  if (work) console.log(JSON.stringify({ commit: candidate, resources: await work.close() }))
  else rmSync(root, { recursive: true, force: true })
}

async function exercise(row) {
  const { template, pin, stages } = row
  row.phase = 'generate'
  const start = performance.now()
  const args = template === 'canonical' ? [] : ['--template', template]
  if (row.scenario === 'archive') args.push('--plumego-version', pin)
  command(root, 'new', 'sample', ...args)
  const cwd = join(root, template)
  renameSync(join(root, 'sample'), cwd)
  const mod = readFileSync(join(cwd, 'go.mod'), 'utf8')
  assert.ok(!mod.includes('replace '), 'Unexpected local dependency. Run outside a Plumego checkout and check TMPDIR.')
  assert.ok(mod.includes('plumego ' + pin), 'Unexpected generated framework version')
  stages.push('generate')
  row.phase = 'selection'
  const downloadStart = performance.now()
  run(cwd, 'go', 'mod', 'tidy')
  const tidyMs = Math.round(performance.now() - downloadStart)
  const selected = JSON.parse(run(cwd, 'go', 'list', '-m', '-json', 'github.com/birdordev/plumego'))
  row.selected = selected.Version
  verifySelection(selected, pin)
  row.phase = 'build'
  assert.equal(command(cwd, 'doctor').status, 'ready')
  const preview = command(cwd, 'agents', 'validate-diff', '--dry-run')
  assert.equal(preview.base, 'initial')
  assert.deepEqual(preview.commands, ['make gates'])
  const actual = command(cwd, 'agents', 'validate-diff')
  assert.equal(actual.profile, preview.profile)
  stages.push('build')
  const ready = await probe(cwd, template, stages, row)
  if (template === 'canonical') {
    row.phase = 'restart'
    await probe(cwd)
    stages.push('restart')
    row.phase = 'handoff'
    run(cwd, 'git', 'add', '.')
    run(cwd, 'git', '-c', 'user.email=smoke@example.invalid', '-c', 'user.name=Smoke', 'commit', '-qm', 'Baseline')
    handoff(cwd)
    writeFileSync(join(cwd, 'internal/handler/regression_test.go'), 'package handler\n\nimport "testing"\n\nfunc TestRegression(t *testing.T) { t.Fatal("regression") }\n')
    assert.throws(() => command(cwd, 'agents', 'validate-diff'), err => err.status === 1 && err.stdout.includes('regression'))
    verifySelection(JSON.parse(run(cwd, 'go', 'list', '-m', '-json', 'github.com/birdordev/plumego')), pin)
    stages.push('handoff')
  }
  return { tidyMs, firstReadyMs: Math.round(ready - start), totalMs: Math.round(performance.now() - start) }
}
