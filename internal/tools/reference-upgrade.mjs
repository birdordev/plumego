// Keep old consumers fixed and report current application coverage separately.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { cleanHead, git, localProxy, modulePath, revision, verifySelection } from './local-module.mjs'
import { workspace } from './upgrade-workspace.mjs'

const base = revision(process.argv[2] || '3210332d45929645da6837ed2ec937a477fbb23d')
const head = cleanHead()
assert.notEqual(base, head, 'Expected distinct baseline and candidate commits')
const go = execFileSync('go', ['version'], { encoding: 'utf8' }).trim()
const fixed = ['standard-service', 'production-service', 'with-sql', 'with-ai', 'with-gateway', 'with-messaging']
const probes = {
  'with-ai': ['TestSummaryEmptyDeltas', 'TestSummaryEmptyDeltaThenTimeout'],
  'with-sql': ['TestTwoProcessCancellationRecovery', 'TestAcceptanceFailureIsolation'],
  'with-scheduler': ['TestResultDeduperRejectsInvalidScope'],
}
const rows = []
const work = workspace('references', 1024)
const { dir } = work

function check(app, consumer, versions, env) {
  const cwd = join(dir, 'reference', app)
  const archive = join(dir, app + '.tar')
  let blocked
  for (const [stage, version] of Object.entries(versions)) {
    const row = { app, base, head, go, stage, version, consumer, scenario: 'archive',
      framework: stage === 'candidate' || stage === 'current' ? head : base, passed: false }
    let phase = 'extract'
    const start = performance.now()
    function run(...args) {
      return execFileSync('go', args, { env, cwd, encoding: 'utf8', timeout: 300000, maxBuffer: 16 << 20 }).trim()
    }
    try {
      if (blocked) {
        row.status = 'not-run'
        row.firstFailure = blocked
        continue
      }
      if (stage === 'baseline' || stage === 'current') {
        mkdirSync(cwd, { recursive: true })
        git('archive', '-o', archive, consumer + ':reference/' + app)
        execFileSync('tar', ['-xf', archive], { cwd })
        run('mod', 'edit', '-dropreplace=' + modulePath)
      }
      phase = 'selection'
      run('mod', 'edit', '-require=' + modulePath + '@' + version)
      run('mod', 'download', modulePath)
      row.selected = verifySelection(JSON.parse(run('list', '-mod=readonly', '-m', '-json', modulePath)), version)
      phase = 'build'
      run('build', '-mod=readonly', './...')
      phase = 'test'
      const output = run('test', '-json', '-mod=readonly', '-count=1', '-timeout', '60s', './...')
      if (stage === 'current') {
        const tests = output.split('\n').map(line => JSON.parse(line)).filter(e => e.Action === 'pass').map(e => e.Test)
        row.probes = probes[app]
        for (const test of row.probes) assert.ok(tests.includes(test), 'Missing test ' + test)
      }
      row.passed = true
      row.status = 'passed'
    } catch (error) {
      row.firstFailure = phase
      row.status = error.code === 'ENOENT' || phase === 'extract' ? 'blocked' : 'failed'
      if (stage === 'baseline') blocked = 'baseline'
      process.exitCode = 1
      console.error(app, stage, phase, error.code || error.name)
      if (phase === 'test' && error.stdout) {
        for (const line of error.stdout.split('\n')) {
          if (!line.includes('"Action":"fail"')) continue
          const { Package, Test } = JSON.parse(line)
          console.error(Package, Test)
        }
      }
    } finally {
      row.ms = Math.round(performance.now() - start)
      rows.push(row)
      console.log(JSON.stringify(row))
    }
  }
  rmSync(cwd, { recursive: true, force: true })
  rmSync(archive, { force: true })
}

try {
  const proxy = localProxy(dir)
  const env = { ...proxy.env, ...work.env }
  delete env.PLUMEGO_TEST_POSTGRES_DSN
  const baseline = proxy.publish(base)
  const candidate = proxy.publish(head)
  for (const app of fixed) check(app, base, { baseline, candidate, rollback: baseline }, env)
  for (const app of Object.keys(probes)) check(app, head, { current: candidate }, env)
  assert.equal(cleanHead(), head)
} finally {
  const resources = await work.close()
  console.log(JSON.stringify({ head, base, go, ...resources, fixed: rows.filter(r => r.passed && r.consumer === base).length,
    current: rows.filter(r => r.passed && r.consumer === head).length, firstFailure: rows.find(r => !r.passed) ?? null }))
}
