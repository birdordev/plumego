import { execFileSync } from 'node:child_process'
import { consumerStage } from './local-module.mjs'
import { cpSync, renameSync, writeSync, mkdtempSync, readFileSync, rmSync, writeFileSync, mkdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import assert from 'node:assert/strict'

const root = fileURLToPath(new URL('../../', import.meta.url))
assert.ok(process.argv[2], 'Specify the standalone mini-saas-api repository')
const app = resolve(process.argv[2])
const target = 'github.com/birdordev/plumego'
const old = 'github.com/spcent/plumego'
const pin = readFileSync(join(root, 'cmd/plumego/go.mod'), 'utf8').match(/github\.com\/birdordev\/plumego (v\S+)/)[1]
function git(cwd, ...args) {
  return execFileSync('git', args, { cwd, encoding: 'utf8' })
}
const commit = process.env.PLUMEGO_UPGRADE_COMMIT || git(app, 'rev-parse', 'HEAD').trim()
assert.match(commit, /^[a-f0-9]{40}$/)
const framework = git(root, 'rev-parse', 'HEAD').trim()
const cwd = mkdtempSync(join(tmpdir(), 'mini-saas-upgrade-'))
const cli = join(cwd, 'plumego')
function diagnose() {
  const { data } = JSON.parse(execFileSync(cli, ['--format', 'json', 'agents', 'diagnose', '--dir', cwd], { encoding: 'utf8' }))
  assert.equal(data.version, 1)
  assert.equal(data.target, pin)
  return data.findings
}
const projectData = join(cwd, '.project-data')
function go(...args) {
  execFileSync('go', args, { cwd, stdio: 'inherit', env: { ...process.env, GOWORK: 'off' } })
}
function check(stage) {
  console.log(JSON.stringify({ stage, commit, framework, pin }))
  go('build', '-mod=readonly', './...')
  go('vet', '-mod=readonly', './...')
  const output = execFileSync('go', ['test', '-json', '-mod=readonly', '-count=1', '-race', '-timeout', '60s', './...'], {
    cwd, encoding: 'utf8', maxBuffer: 16 << 20,
    env: { ...process.env, GOWORK: 'off', PROJECT_DATA: projectData, PROJECT_PHASE: stage },
  })
  assert.ok(output.trim().split('\n').map(line => JSON.parse(line)).some(event =>
    event.Action === 'pass' && event.Test === 'TestUpgradeProject' && event.Package === 'mini-saas-api/internal/domain/project'),
  'Missing persisted project check')
  assert.ok(output.trim().split('\n').map(line => JSON.parse(line)).some(event =>
    event.Action === 'pass' && event.Test === 'TestUpgradeHTTP' && event.Package === 'mini-saas-api/internal/app'),
  'Missing authorized HTTP check')
  const evidence = consumerStage(cwd, stage, pin, commit, 'project-kv', process.env)
  if (process.env.PLUMEGO_UPGRADE_FD === '3') writeSync(3, JSON.stringify(evidence) + '\n')
}
try {
  go('-C', join(root, 'cmd/plumego'), 'build', '-mod=readonly', '-o', cli, '.')
  const sources = new Set()
  // Read only committed sources, excluding local configuration, environment files, and edits.
  for (const path of git(app, 'ls-tree', '-rz', '--name-only', commit).split('\0')) {
    if (!path.endsWith('.go') && path !== 'go.mod') continue
    const file = join(cwd, path)
    mkdirSync(dirname(file), { recursive: true })
    writeFileSync(file, git(app, 'show', commit + ':' + path))
    if (path.endsWith('.go')) sources.add(path)
  }
  const mod = join(cwd, 'go.mod')
  assert.match(readFileSync(mod, 'utf8'), /^module mini-saas-api\s/)
  const edits = diagnose().filter(f => f.code === 'legacy_import')
  // Apply edits in reverse order to preserve earlier byte offsets.
  for (const { file, edit } of edits.sort((a, b) => b.edit.offset - a.edit.offset)) {
    assert.ok(sources.has(file))
    assert.equal(edit.before, old)
    assert.equal(edit.after, target)
    const name = join(cwd, file)
    const src = readFileSync(name)
    const start = edit.offset
    assert.ok(Number.isSafeInteger(start) && start > 0)
    assert.equal(src.subarray(start, start + old.length).toString(), old)
    writeFileSync(name, Buffer.concat([src.subarray(0, start), Buffer.from(target), src.subarray(start + old.length)]))
  }
  go('mod', 'edit', '-dropreplace=' + old, '-dropreplace=' + target, '-droprequire=' + old, '-require=' + target + '@' + pin)
  go('mod', 'tidy')
  const remaining = diagnose().filter(f => ['legacy_import', 'legacy_module', 'framework_replace', 'missing_pin', 'pin_drift'].includes(f.code))
  assert.deepEqual(remaining, [])
  console.log(JSON.stringify({ repairedImports: edits.length }))
  const original = readFileSync(mod)
  writeFileSync(join(cwd, 'internal/domain/project/plumego_upgrade_test.go'),
    readFileSync(join(root, 'internal/tools/testdata/upgrade/project_test.go.txt')), { flag: 'wx' })
  writeFileSync(join(cwd, 'internal/app/plumego_upgrade_test.go'),
    readFileSync(join(root, 'internal/tools/testdata/upgrade/http_test.go.txt')), { flag: 'wx' })
  check('baseline')
  const stores = [projectData, projectData + '-http']
  for (const store of stores) cpSync(store, store + '-backup', { recursive: true })
  try {
    go('mod', 'edit', '-replace=' + target + '=' + (process.env.PLUMEGO_UPGRADE_SNAPSHOT || root))
    check('candidate')
    writeFileSync(mod, original)
    check('rollback')
  } catch (error) {
    writeFileSync(mod, original)
    for (const store of stores) {
      rmSync(store, { recursive: true, force: true })
      renameSync(store + '-backup', store)
    }
    check('recovery')
    throw error
  }
} finally {
  rmSync(cwd, { recursive: true, force: true })
}
