// Verify one immutable candidate sequentially. Never reuse another run's verdict.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdirSync, readFileSync, renameSync, rmdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { archiveVersion, cleanHead, revision, root, templateInventory } from './local-module.mjs'
import { contracts } from './adapter-contract.mjs'

export function verifyReferences(rows, head, base, go) {
  const summary = rows.at(-1)
  assert.equal(summary.head, head)
  assert.equal(summary.base, base)
  assert.equal(summary.go, go)
  assert.equal(summary.firstFailure, null)
  assert.equal(summary.fixed, 18)
  assert.equal(summary.current, 3)
  const expected = ['standard-service', 'production-service', 'with-sql', 'with-ai', 'with-gateway', 'with-messaging']
    .flatMap(app => ['baseline', 'candidate', 'rollback'].map(stage => [app, stage]))
  for (const app of ['with-ai', 'with-sql', 'with-scheduler']) expected.push([app, 'current'])
  assert.deepEqual(rows.slice(0, -1).map(r => [r.app, r.stage]), expected)
  for (const row of rows.slice(0, -1)) {
    const framework = ['candidate', 'current'].includes(row.stage) ? head : base
    assert.ok(row.head === head && row.base === base && row.go === go && row.passed === true)
    assert.equal(row.consumer, row.stage === 'current' ? head : base)
    assert.equal(row.framework, framework)
    assert.equal(row.selected, archiveVersion(framework))
    assert.equal(row.scenario, 'archive')
  }
  return summary
}

export function verifyTemplates(rows, head, pin, names) {
  const { commit, resources } = rows.at(-1)
  const summary = rows.at(-2)
  assert.ok(commit === head && summary.commit === head && resources.samples > 0)
  assert.equal(summary.total, 22)
  assert.deepEqual(summary.failures, [])
  assert.match(summary.cliSHA256, /^[a-f0-9]{64}$/)
  assert.equal(names.length, 11)
  assert.equal(new Set(names).size, 11)
  const expected = new Set(names.flatMap(name => ['pin/' + name, 'archive/' + name]))
  for (const row of rows.slice(0, -2)) {
    assert.ok(expected.delete(row.scenario + '/' + row.template), 'Unexpected or repeated template')
    assert.equal(row.cliSHA256, summary.cliSHA256)
    assert.equal(row.commit, head)
    assert.ok(row.passed === true && row.shutdown === 'clean')
    assert.equal(row.selected, row.scenario === 'pin' ? pin : archiveVersion(head))
    assert.equal(row.pin, row.selected)
    const stages = ['generate', 'build', 'ready', 'request', 'shutdown']
    if (row.template === 'canonical') stages.push('restart', 'handoff')
    assert.deepEqual(row.stages, stages)
  }
  assert.equal(expected.size, 0, 'Missing template')
  return { ...summary, ...resources }
}

function run(script, ...args) {
  const stream = script === 'upgrade-matrix' && !args.includes('--review')
  const result = spawnSync(process.execPath, [join(root, 'internal/tools', script + '.mjs'), ...args], {
    cwd: root, encoding: 'utf8', stdio: ['ignore', stream ? 'inherit' : 'pipe', 'inherit'], maxBuffer: 16 << 20,
  })
  if (result.error) throw result.error
  assert.equal(result.status, 0, script + ' failed')
  if (stream) return
  return result.stdout.trim().split('\n').map(line => JSON.parse(line))
}

function checkAdapters(rows, head, drivers) {
  assert.deepEqual(rows.map(row => row.driver ?? 'local'), drivers)
  for (const row of rows) {
    assert.equal(row.commit, head)
    if (row.driver) assert.equal(row.passed, true)
    else {
      assert.equal(row.version, archiveVersion(head))
      assert.ok(row.rejectedBrokenAdapter && row.rejectedIgnoredCancellation && row.changedBusinessFiles === 0)
    }
    assert.deepEqual(row.checks, contracts[row.driver ? 'database' : 'local'].toSorted())
  }
  return { checks: rows.reduce((n, row) => n + row.checks.length, 0), drivers }
}

function pinConsumers(cases) {
  const commits = {}
  for (const [name, key] of [['mini-saas-api', 'PLUMEGO_MINI_COMMIT'], ['cloud-manager', 'PLUMEGO_CLOUD_COMMIT']]) {
    const ref = process.env[key] || 'HEAD'
    commits[name] = execFileSync('git', ['rev-parse', '--verify', '--end-of-options', ref + '^{commit}'],
      { cwd: join(cases, name), encoding: 'utf8' }).trim()
    process.env[key] = commits[name]
  }
  const mod = readFileSync(join(cases, 'dbadmin/go.mod'), 'utf8')
  assert.ok(mod.includes('github.com/go-sql-driver/mysql '), 'Missing MySQL driver pin')
  execFileSync('docker', ['image', 'inspect', 'postgres:17-alpine', 'mysql:8.4'], { stdio: 'ignore' })
  return commits
}

function certify(mode, cases) {
  assert.ok(mode === 'repository' || mode === 'full')
  const full = mode === 'full'
  if (full) assert.ok(cases, 'Expected CASES with dbadmin, mini-saas-api and cloud-manager')
  const directory = join(root, '.local', 'compatibility')
  mkdirSync(directory, { recursive: true })
  const lock = join(directory, 'running')
  mkdirSync(lock)
  try {
    const head = cleanHead()
    const base = revision('3210332d45929645da6837ed2ec937a477fbb23d')
    const go = execFileSync('go', ['version'], { encoding: 'utf8' }).trim()
    const cli = join(root, 'cmd/plumego')
    const pin = readFileSync(join(cli, 'go.mod'), 'utf8').match(/github\.com\/birdordev\/plumego (v\S+)/)[1]
    const names = templateInventory()
    const history = join(directory, 'applications.jsonl')
    const stages = {
      adapters: () => checkAdapters(run('adapter-smoke'), head, ['local']),
      references: () => verifyReferences(run('reference-upgrade', base), head, base, go),
      templates: () => verifyTemplates(run('application-smoke', '--matrix'), head, pin, names),
    }
    if (full) {
      stages.databases = () => checkAdapters(run('dialect-smoke', join(cases, 'dbadmin')), head, ['pgx', 'mysql'])
      stages.applications = () => {
        run('upgrade-matrix', cases, history)
        const [summary] = run('upgrade-matrix', cases, history, '--review')
        assert.ok(summary.passed && summary.framework === head)
        return summary
      }
    }
    const report = { at: new Date().toISOString(), mode, head, base, go, passed: false, stages: {} }
    const output = join(directory, mode + '.json')
    function save() {
      writeFileSync(output + '.tmp', JSON.stringify(report, null, 2) + '\n', { mode: 0o600 })
      renameSync(output + '.tmp', output)
    }
    report.pending = 'preflight'
    save()
    if (full) report.consumers = pinConsumers(cases)
    for (const [name, execute] of Object.entries(stages)) {
      report.pending = name
      save()
      const start = performance.now()
      console.log('Checking', name, head)
      const summary = execute()
      assert.equal(cleanHead(), head)
      report.stages[name] = { ...summary, elapsedMs: Math.round(performance.now() - start) }
      console.log(JSON.stringify(report.stages[name]))
    }
    delete report.pending
    report.passed = true
    save()
  } finally {
    rmdirSync(lock)
  }
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) certify(...process.argv.slice(2))
