// Test a fixed set of baseline consumers across two local, versioned archives.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const modulePath = 'github.com/birdordev/plumego'
const libraries = ['go.mod', 'plumego.go', 'core', 'router', 'contract', 'middleware',
  'security', 'store', 'health', 'log', 'metrics', 'x', 'internal']
const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
const revision = ref => git('rev-parse', '--verify', '--end-of-options', ref + '^{commit}')
const base = revision(process.argv[2] || 'HEAD^')
const head = revision('HEAD')
assert.notEqual(base, head, 'Expected distinct baseline and candidate commits')
const go = execFileSync('go', ['version'], { encoding: 'utf8' }).trim()
const cache = execFileSync('go', ['env', 'GOMODCACHE'], { encoding: 'utf8' }).trim()
mkdirSync(join(root, '.local'), { recursive: true })
const dir = mkdtempSync(join(root, '.local/reference-upgrade-'))
const proxy = join(dir, 'proxy')
const env = {
  ...process.env, GOWORK: 'off', GOENV: 'off', GOFLAGS: '-modcacherw', GOTOOLCHAIN: 'local',
  GOMODCACHE: join(dir, 'modules'), GOVCS: '*:off', GONOPROXY: 'none', GOSUMDB: 'off',
  GOPROXY: [proxy, join(cache, 'cache/download')].map(p => pathToFileURL(p).href).join(','),
}
function publish(commit) {
  const mod = git('show', commit + ':go.mod')
  assert.equal(mod.split('\n')[0], 'module ' + modulePath)
  const version = 'v0.0.0-local.' + commit
  const prefix = join(proxy, modulePath, '@v', version)
  writeFileSync(prefix + '.mod', mod + '\n')
  writeFileSync(prefix + '.info', JSON.stringify({ Version: version, Time: git('show', '-s', '--format=%cI', commit) }))
  git('archive', '--format=zip', '--prefix=' + modulePath + '@' + version + '/', '-o', prefix + '.zip', commit, ...libraries)
  return version
}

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
    const row = { app, base, head, go, stage, version }
    try {
      run('mod', 'edit', '-require=' + modulePath + '@' + version)
      run('mod', 'download', modulePath)
      const mod = JSON.parse(run('list', '-m', '-json', modulePath))
      assert.equal(mod.Version, version)
      assert.equal(mod.Replace, undefined)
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
  mkdirSync(join(proxy, modulePath, '@v'), { recursive: true })
  const baseline = publish(base)
  const candidate = publish(head)
  for (const app of ['standard-service', 'production-service', 'with-sql', 'with-ai']) {
    check(app, baseline, candidate)
  }
} finally {
  rmSync(dir, { recursive: true, force: true })
}
