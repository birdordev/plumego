// Test a fixed set of baseline consumers across two local, versioned archives.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { cleanHead, git, localProxy, modulePath, revision, root, verifySelection } from './local-module.mjs'

const base = revision(process.argv[2] || 'd9d6ed6b5f5aef41125102068245b54030d83b2c')
const head = cleanHead()
assert.notEqual(base, head, 'Expected distinct baseline and candidate commits')
const go = execFileSync('go', ['version'], { encoding: 'utf8' }).trim()
mkdirSync(join(root, '.local'), { recursive: true })
const dir = mkdtempSync(join(root, '.local/reference-upgrade-'))
const { env, publish } = localProxy(dir)

function check(app, baseline, candidate) {
  const cwd = join(dir, app)
  mkdirSync(cwd)
  const archive = join(dir, app + '.tar')
  git('archive', '-o', archive, base + ':reference/' + app)
  execFileSync('tar', ['-xf', archive], { cwd })
  function run(...args) {
    return execFileSync('go', args, { env, cwd, encoding: 'utf8', timeout: 300000 }).trim()
  }
  run('mod', 'edit', '-dropreplace=' + modulePath)
  for (const [stage, version] of [['baseline', baseline], ['candidate', candidate], ['rollback', baseline]]) {
    const row = { app, base, head, go, stage, version, consumer: base, scenario: 'archive', framework: stage === 'candidate' ? head : base }
    try {
      run('mod', 'edit', '-require=' + modulePath + '@' + version)
      run('mod', 'download', modulePath)
      const mod = JSON.parse(run('list', '-m', '-json', modulePath))
      row.selected = verifySelection(mod, version)
      run('build', '-mod=readonly', './...')
      run('test', '-mod=readonly', '-count=1', '-timeout', '60s', './...')
      console.log(JSON.stringify({ ...row, passed: true }))
    } catch (error) {
      console.error(JSON.stringify({ ...row, passed: false }))
      console.error(error.stdout || error.message)
      process.exitCode = 1
      if (stage === 'baseline') break
    }
  }
}

try {
  const baseline = publish(base)
  const candidate = publish(head)
  for (const app of ['standard-service', 'production-service', 'with-sql', 'with-ai']) {
    try {
      check(app, baseline, candidate)
    } finally {
      rmSync(join(dir, app), { recursive: true, force: true })
      rmSync(join(dir, app + '.tar'), { force: true })
    }
  }
} finally {
  rmSync(dir, { recursive: true, force: true })
}
