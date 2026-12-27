// Keep all business code in the external module. Only test assembly varies.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanHead, localProxy, modulePath, root, verifySelection } from './local-module.mjs'

const commit = cleanHead()
const local = join(root, '.local')
mkdirSync(local, { recursive: true })
const dir = mkdtempSync(join(local, 'plumego-adapters-'))
try {
  const { env, publish } = localProxy(dir)
  const version = publish(commit)
  const fixtures = join(root, 'internal/tools/testdata/consumer')
  const sql = join(root, 'reference/with-sql')
  const graph = JSON.parse(execFileSync('go', ['mod', 'edit', '-json'], { cwd: sql, env }))
  const driver = graph.Require.find(r => r.Path === 'modernc.org/sqlite')
  assert.ok(driver?.Version, 'SQLite driver pin missing')
  const requirements = graph.Require.filter(r => r.Path !== modulePath).map(r =>
    'require ' + r.Path + ' ' + r.Version + (r.Indirect ? ' // indirect' : ''))
  writeFileSync(join(dir, 'go.mod'), ['module example.org/app', '', 'go 1.26.0', '',
    'require ' + modulePath + ' ' + version, ...requirements, ''].join('\n'))
  copyFileSync(join(sql, 'go.sum'), join(dir, 'go.sum'))
  delete env.BROKEN_ADAPTER
  delete env.BROKEN_DEDUPE
  for (const file of ['service.go', 'provider_test.go', 'discovery_test.go', 'dedupe_test.go', 'drain_test.go']) {
    copyFileSync(join(fixtures, file + '.txt'), join(dir, file))
  }
  const business = () => readFileSync(join(dir, 'service.go'))
  const initial = business()
  const run = (...args) => execFileSync('go', args, { cwd: dir, env, encoding: 'utf8' })
  run('mod', 'download', modulePath)
  verifySelection(JSON.parse(run('list', '-m', '-json', modulePath)), version)
  const args = ['test', '-mod=readonly', '-race', '-count=1', '-timeout=30s', '-v']
  const passed = run(...args)
  console.log(passed)
  const drains = ['complete', 'cancelled']
  for (const mode of drains) assert.ok(passed.includes('--- PASS: TestStreamDrain/' + mode + ' ('))
  const backends = ['kv', 'sql']
  for (const backend of backends) assert.ok(passed.includes('--- PASS: TestCompletion/' + backend + ' ('))
  const reject = (test, flag, message) => {
    const probe = spawnSync('go', [...args, '-run=' + test], {
      cwd: dir, env: { ...env, [flag]: '1' }, encoding: 'utf8',
    })
    assert.equal(probe.status, 1, probe.stderr || probe.stdout)
    assert.ok(probe.stdout.includes(message), probe.stderr + probe.stdout)
  }
  reject('^TestDiscovery$', 'BROKEN_ADAPTER', 'revoked backend still reachable')
  reject('^TestCompletion$/^kv$', 'BROKEN_DEDUPE', 'canceled completion accepted')
  assert.deepEqual(initial, business())
  console.log(JSON.stringify({ commit, version, scenario: 'archive', changedBusinessFiles: 0,
    assembly: 'dedupe_test.go', sqlite: driver.Version, backends, drains, rejectedBrokenAdapter: true,
    rejectedIgnoredCancellation: true }))
} finally {
  rmSync(dir, { recursive: true, force: true })
}
