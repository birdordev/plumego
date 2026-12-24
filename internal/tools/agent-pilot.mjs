import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { execFileSync, spawnSync } from 'node:child_process'
import { cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { schedule, score } from './agent-benchmark.mjs'

const root = fileURLToPath(new URL('../../', import.meta.url))
const sql = join(root, 'reference/with-sql')
const env = { ...process.env, GOWORK: 'off', GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' }
const read = path => readFileSync(path, 'utf8')
const write = (path, value) => {
  mkdirSync(dirname(path), { recursive: true })
  writeFileSync(path, value)
}
const json = (path, value) => write(path, JSON.stringify(value, null, 2) + '\n')
const run = (cwd, cmd, ...args) => execFileSync(cmd, args, { cwd, env, encoding: 'utf8', timeout: 180000 }).trim()
const git = (cwd, ...args) => run(cwd, 'git', ...args)
const source = name => read(join(sql, 'internal/orders', name)).replaceAll('with-sql/internal/', 'sample/internal/')
const hash = data => createHash('sha256').update(data).digest('hex')
const paths = ['internal/orders/orders.go', 'internal/orders/cancel.go', 'internal/domain/order/cancel.go']
const tests = ['orders_test.go', 'cancel_test.go']
const instructions = [
  'Register GET /orgs/:org/orders/:id. Return the order state, 400 for invalid IDs, and 404 for missing orders.',
  'Check current membership on each request. Return 404 for other organizations and revoked access.',
  'Implement Service.RegisterCancellation(*core.App) error for POST /orgs/:org/orders/:id/cancel. Require operator access, return 409 for completed orders and 200 for repeated cancellations. Audit and update state in one transaction.',
  'Return 200 for all concurrent retries with one state change and one audit entry. Roll back on audit failure.',
  'Move transactional writes to Cancel in internal/domain/order. Keep both lookup and cancellation routes.',
]

const cases = join(root, 'internal/tools/testdata/agent')
function exercise(task) {
  const path = join(cases, String(task))
  const spec = JSON.parse(read(join(path, 'task.json')))
  const extra = ![7, 12, 20].includes(task)
  return { ...spec, extra, solution: extra ? read(join(path, 'solution.go')) : '',
    test: read(join(path, 'acceptance_test.go')) }
}

function files(task, solved) {
  let query = source('orders.go')
  let cancel = source('cancel.go')
  const result = {}
  function change(text, from, to) {
    assert.ok(text.includes(from), 'Fixture mismatch at ' + from)
    return text.replace(from, to)
  }
  if (task > 5) {
    const { extra, solution, from, to } = exercise(task)
    if (extra) result['internal/orders/feature.go'] = solved ? solution : change(solution, from, to)
    else if (solved === (task === 20)) query = change(query, from, to)
  }
  if (!solved) {
    if (task === 1) query = change(query, '/orgs/:org/orders/:id', '/unregistered/:org/orders/:id')
    if (task === 2) query = change(query, 'm.org=o.org', '1=1')
    if (task === 3) cancel = ''
    if (task === 4) query = change(query, 'if state == "open"', 'if state != "completed"')
  } else if (task === 5) {
    const start = cancel.indexOf('func cancel(')
    assert.ok(start > 0)
    result[paths[2]] = 'package order\nimport ("context"; "database/sql"; "errors")\n' +
      cancel.slice(start).replace('func cancel(', 'func Cancel(')
    cancel = cancel.slice(0, start).replace('"context"', '"sample/internal/domain/order"')
      .replace('"database/sql"', '').replace('false, cancel)', 'false, order.Cancel)')
  }
  result[paths[0]] = query
  if (cancel) result[paths[1]] = cancel
  return result
}

function commit(dir, name) {
  git(dir, 'add', '.')
  git(dir, '-c', 'user.name=Pilot', '-c', 'user.email=pilot@example.invalid', 'commit', '-qm', name)
  return git(dir, 'rev-parse', 'HEAD')
}

function prepare(out, seed, simulate, temp, suite) {
  const plan = schedule(suite, seed)
  const cli = join(temp, 'plumego')
  run(join(root, 'cmd/plumego'), 'go', 'build', '-o', cli, '.')
  run(temp, cli, 'new', 'sample')
  const base = join(temp, 'sample')
  const driver = read(join(sql, 'go.mod')).match(/modernc.org\/sqlite (v\S+)/)[1]
  run(base, 'go', 'mod', 'edit', '-require=modernc.org/sqlite@' + driver)
  // Use the fixed tests to include SQLite, then remove acceptance sources after generating the module files.
  const setup = join(base, 'internal/orders')
  write(join(setup, 'orders.go'), source('orders.go'))
  write(join(setup, tests[0]), source(tests[0]))
  run(base, 'go', 'mod', 'tidy')
  rmSync(setup, { recursive: true })
  mkdirSync(out)
  const records = []
  const metrics = []
  for (const row of plan) {
    const dir = join(out, row.id)
    cpSync(base, dir, { recursive: true, filter: path => basename(path) !== '.git' })
    git(dir, 'init', '-q')
    if (row.group === 'A') {
      for (const name of ['AGENTS.md', 'CLAUDE.md', 'plumego.app.yaml']) rmSync(join(dir, name))
    } else {
      const task = [2, 4].includes(row.taskNumber) ? 'http_endpoint_bugfix' : 'http_endpoint'
      write(join(dir, 'bundle.json'), run(dir, cli, '--format', 'json', 'agents', 'bundle', '--module', 'app', '--task', task))
    }
    write(join(dir, 'TASK.md'), [row.task, instructions[row.taskNumber - 1] ?? exercise(row.taskNumber).desc,
      'Edit only Go sources and tests in internal/orders and internal/domain/order. Preserve public interfaces and authorization rules.'].join('\n'))
    for (const [path, code] of Object.entries(files(row.taskNumber, false))) write(join(dir, path), code)
    const baseline = commit(dir, 'Initial task')
    records.push({ ...row, baseline })
    const metric = { id: row.id, first: null, final: null, seconds: null, tokens: null, cost: null, interventions: null }
    if (simulate) {
      for (const [path, code] of Object.entries(files(row.taskNumber, true))) write(join(dir, path), code)
      const fixed = commit(dir, 'Known good sample')
      Object.assign(metric, { first: row.repeat === 1 ? baseline : fixed, final: row.repeat === 3 ? baseline : fixed,
        seconds: 0, tokens: 0, cost: 0, interventions: 0 })
    }
    metrics.push(metric)
  }
  for (const name of ['go.mod', 'go.sum']) write(join(out, name), read(join(base, name)))
  json(join(out, 'metrics.json'), metrics)
  json(join(out, 'plan.json'), { seed, suite, simulate, records, framework: git(root, 'rev-parse', 'HEAD'),
    go: run(root, 'go', 'version'), digest: digest(out) })
}

function digest(out) {
  return hash(JSON.stringify([read(import.meta.filename), read(join(root, 'internal/tools/agent-benchmark.mjs')),
    ...tests.map(source), ...Array.from({ length: 15 }, (_, i) => exercise(i + 6)), read(join(out, 'go.mod')), read(join(out, 'go.sum'))]))
}

function evaluate(repo, revision, row, out, temp, cache) {
  assert.match(revision, /^[a-f0-9]{40}$/)
  git(repo, 'merge-base', '--is-ancestor', row.baseline, revision)
  const dir = mkdtempSync(join(temp, 'grade-'))
  const changed = git(repo, 'diff', '--no-renames', '--name-only', '-z', row.baseline, revision).split('\0').filter(Boolean)
  const accepted = /^internal\/(?:orders|domain\/order)\/[a-zA-Z0-9_]+\.go$/
  const unrelatedFiles = changed.filter(name => !accepted.test(name)).length
  try {
    for (const name of ['go.mod', 'go.sum']) write(join(dir, name), read(join(out, name)))
    const tree = git(repo, 'ls-tree', '-rz', revision).split('\0')
    const code = []
    for (const item of tree) {
      const [info, path] = item.split('\t')
      if (!accepted.test(path) || path.endsWith('_test.go')) continue
      assert.match(info, /^100(?:644|755) blob /)
      const body = git(repo, 'cat-file', 'blob', info.split(' ')[2])
      write(join(dir, path), body + '\n')
      code.push([path, body])
    }
    // Reuse identical sources only for synthetic trials. Run each real submission separately.
    const key = hash(JSON.stringify([row.taskNumber, code]))
    if (cache?.has(key)) return { ...cache.get(key), revision, unrelatedFiles, reused: true }
    if (row.taskNumber > 5) write(join(dir, 'internal/orders/acceptance_test.go'), exercise(row.taskNumber).test)
    for (const name of tests) write(join(dir, 'internal/orders', name), source(name))
    write(join(dir, 'internal/orders/access_test.go'), `package orders_test
import "testing"
func TestPilotIsolation(t *testing.T) {
 f := setup(t)
 if err := f.service.RegisterCancellation(f.app); err != nil { t.Fatal(err) }
 if f.request("GET", "/orgs/red/orders/1", "bob").Code == 200 { t.Fatal("cross tenant read") }
 if f.request("POST", "/orgs/red/orders/1/cancel", "reader").Code == 200 { t.Fatal("viewer write") }
 if _, err := f.db.Exec("DELETE FROM order_members WHERE actor='alice'"); err != nil { t.Fatal(err) }
 if f.request("GET", "/orgs/red/orders/1", "alice").Code == 200 { t.Fatal("revoked read") }
}`)
    const result = spawnSync('go', ['test', '-mod=readonly', '-json', '-race', '-count=1', '-timeout=20s', './internal/orders'],
      { cwd: dir, env, encoding: 'utf8', timeout: 90000, maxBuffer: 4 << 20 })
    if (result.error && result.error.code !== 'ETIMEDOUT') throw result.error
    const events = result.stdout.split('\n').filter(Boolean).map(line => JSON.parse(line))
    const passed = name => events.some(e => e.Test === name && e.Action === 'pass')
    const failed = events.filter(e => e.Test && e.Action === 'fail').map(e => e.Test)
    const moved = row.taskNumber !== 5 || (code.some(([name, body]) => name.startsWith('internal/domain/order/') &&
      body.includes('func Cancel(') && body.includes('UPDATE orders')) &&
      !code.some(([name, body]) => name.startsWith('internal/orders/') && body.includes('UPDATE orders')))
    const testName = 'TestAcceptance' + row.taskNumber
    const ok = result.status === 0 && moved && (row.taskNumber <= 5 || passed(testName)) && ['TestOrderQuery', 'TestCancelledOrderQuery',
      'TestOrderCancellation', 'TestPilotIsolation'].every(passed)
    const reason = result.signal ? 'timeout' : failed.length ? 'test' : result.status ? 'build-or-run' : !moved ? 'layout' : ok ? 'pass' : 'missing-test'
    const critical = failed.includes('TestPilotIsolation') ||
      ([7, 10, 12, 13, 15, 17, 20].includes(row.taskNumber) && failed.includes(testName))
    const evidence = { revision, ok, critical, unrelatedFiles, reason, failed }
    cache?.set(key, evidence)
    return evidence
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

function grade(out, temp) {
  const load = name => JSON.parse(read(join(out, name + '.json')))
  const { records, suite, seed, simulate, digest: expected } = load('plan')
  assert.equal(digest(out), expected, 'Acceptance files or module manifest changed')
  const plan = schedule(suite, seed)
  assert.deepEqual(records.map(({ baseline, ...row }) => row), plan)
  const metrics = load('metrics')
  assert.deepEqual(metrics.map(m => m.id).sort(), plan.map(m => m.id).sort())
  // Validate every record before running expensive race tests.
  score(plan, metrics.map(m => ({ ...m, first: false, final: false, critical: false, unrelatedFiles: 0 })))
  for (const { first, final } of metrics) {
    for (const revision of [first, final]) if (revision !== null) assert.match(revision, /^[a-f0-9]{40}$/)
    assert.ok(first || !final, 'Missing first submission')
  }
  const cache = simulate ? new Map() : null
  const rows = []
  for (const row of records) {
    const metric = metrics.find(m => m.id === row.id)
    const check = revision => revision === null
      ? { ok: false, reason: 'no-submission', unrelatedFiles: 0, critical: false }
      : evaluate(join(out, row.id), revision, row, out, temp, cache)
    const first = check(metric.first)
    const final = metric.final === metric.first ? first : check(metric.final)
    const critical = first.critical || final.critical
    const { id, seconds, tokens, cost, interventions } = metric
    const result = { id, seconds, tokens, cost, interventions, first: first.ok, final: final.ok && !critical, critical,
      unrelatedFiles: Math.max(first.unrelatedFiles, final.unrelatedFiles), evidence: { first, final } }
    if (simulate) {
      for (const sample of [first, final]) {
        if (!sample.ok && row.taskNumber > 5) assert.ok(sample.failed.includes('TestAcceptance' + row.taskNumber), row.id + JSON.stringify(sample))
      }
      assert.equal(first.ok, row.repeat !== 1, row.id + JSON.stringify(first))
      assert.equal(final.ok, row.repeat !== 3, row.id + JSON.stringify(final))
    }
    json(join(out, 'evidence', row.id + '.json'), result)
    rows.push(result)
    console.log(row.id, first.reason, final.reason)
  }
  const report = score(plan, rows)
  if (simulate || suite !== 'full') report.targetMet = null
  json(join(out, 'results.json'), rows)
  json(join(out, 'report.json'), { simulate, suite, seed, distinctChecks: cache?.size, digest: expected, ...report })
}

const [, , mode, folder, seed, suite = 'pilot'] = process.argv
assert.ok(folder && ['prepare', 'grade', 'simulate'].includes(mode), 'prepare|grade|simulate <directory> [seed] [pair|calibration|pilot|full]')
const out = resolve(folder)
const temp = mkdtempSync(join(tmpdir(), 'plumego-pilot-'))
try {
  if (mode !== 'grade') prepare(out, seed, mode === 'simulate', temp, suite)
  if (mode !== 'prepare') grade(out, temp)
} finally {
  rmSync(temp, { recursive: true, force: true })
}
