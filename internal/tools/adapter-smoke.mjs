// Keep all business code in the external module. Only test assembly varies.
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { cleanHead, localProxy, modulePath, root, verifySelection } from './local-module.mjs'

const commit = cleanHead()
const dir = mkdtempSync(join(tmpdir(), 'plumego-adapters-'))
try {
  const { env, publish } = localProxy(dir)
  const version = publish(commit)
  const fixtures = join(root, 'internal/tools/testdata/consumer')
  writeFileSync(join(dir, 'go.mod'), 'module example.org/app\n\ngo 1.26.0\n\nrequire ' + modulePath + ' ' + version + '\n')
  for (const file of ['service.go', 'provider_test.go', 'discovery_test.go']) {
    copyFileSync(join(fixtures, file + '.txt'), join(dir, file))
  }
  const business = () => readFileSync(join(dir, 'service.go'))
  const initial = business()
  const run = (...args) => execFileSync('go', args, { cwd: dir, env, encoding: 'utf8' })
  run('mod', 'download', modulePath)
  verifySelection(JSON.parse(run('list', '-m', '-json', modulePath)), version)
  const args = ['test', '-mod=readonly', '-race', '-count=1', '-timeout=30s', '-v']
  const negative = spawnSync('go', [...args, '-run=^TestDiscovery$'], {
    cwd: dir, env: { ...env, BROKEN_ADAPTER: '1' }, encoding: 'utf8',
  })
  assert.equal(negative.status, 1)
  assert.match(negative.stdout, /revoked backend still reachable/)
  console.log(run(...args))
  assert.deepEqual(initial, business())
  console.log(JSON.stringify({ commit, version, scenario: 'archive', changedBusinessFiles: 0, rejectedBrokenAdapter: true }))
} finally {
  rmSync(dir, { recursive: true, force: true })
}
