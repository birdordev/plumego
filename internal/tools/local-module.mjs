import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync, writeSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

export const root = fileURLToPath(new URL('../../', import.meta.url))
export const modulePath = 'github.com/birdordev/plumego'
const libraries = ['go.mod', 'plumego.go', 'core', 'router', 'contract', 'middleware',
  'security', 'store', 'health', 'log', 'metrics', 'x', 'internal']
export const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim()
export const revision = ref => git('rev-parse', '--verify', '--end-of-options', ref + '^{commit}')

export function cleanHead() {
  assert.equal(git('status', '--porcelain'), '', 'A clean checkout is required')
  return revision('HEAD')
}

export function verifySelection(mod, expected) {
  assert.equal(mod.Path, modulePath)
  assert.equal(mod.Version, expected, 'Unexpected framework version')
  assert.equal(mod.Replace, undefined, 'Unexpected framework replacement')
  return mod.Version
}

export function templateInventory() {
  const code = readFileSync(join(root, 'cmd/plumego/commands/new.go'), 'utf8')
  const list = code.match(/var newProjectTemplates = \[\]string\{([^}]+)\}/)
  assert.ok(list, 'Cannot read the CLI template inventory')
  return [...list[1].matchAll(/"([^"]+)"/g)].map(m => m[1])
}

export function verifyInventory(templates, probes) {
  assert.deepEqual([...templates].sort(), Object.keys(probes).sort(), 'Template probe inventory drift')
  for (const path of Object.values(probes)) assert.match(path, /^\//)
}

export const archiveVersion = commit => 'v0.0.0-local.g' + commit

export function localProxy(dir) {
  const cache = execFileSync('go', ['env', 'GOMODCACHE'], { encoding: 'utf8' }).trim()
  const proxy = join(dir, 'proxy')
  const env = {
    ...process.env, GOWORK: 'off', GOENV: 'off', GOFLAGS: '-modcacherw', GOTOOLCHAIN: 'local',
    GOMODCACHE: join(dir, 'modules'), GOVCS: '*:off', GONOPROXY: 'none', GOSUMDB: 'off',
    GOPROXY: [proxy, join(cache, 'cache/download')].map(p => pathToFileURL(p).href).join(','),
  }
  function publish(commit) {
    const mod = git('show', commit + ':go.mod')
    assert.equal(mod.split('\n')[0], 'module ' + modulePath)
    const version = archiveVersion(commit)
    const prefix = join(proxy, modulePath, '@v', version)
    writeFileSync(prefix + '.mod', mod + '\n')
    writeFileSync(prefix + '.info', JSON.stringify({ Version: version, Time: git('show', '-s', '--format=%cI', commit) }))
    git('archive', '--format=zip', '--prefix=' + modulePath + '@' + version + '/', '-o', prefix + '.zip', commit, ...libraries)
    return version
  }
  mkdirSync(join(proxy, modulePath, '@v'), { recursive: true })
  return { env, publish }
}

export function selectCandidate(go) {
  const version = process.env.PLUMEGO_UPGRADE_ARCHIVE
  if (!version) {
    go('mod', 'edit', '-replace=' + modulePath + '=' + (process.env.PLUMEGO_UPGRADE_SNAPSHOT || root))
    return
  }
  assert.equal(version, archiveVersion(revision('HEAD')))
  go('mod', 'edit', '-dropreplace=' + modulePath, '-require=' + modulePath + '@' + version)
  go('mod', 'download', modulePath)
}

// Use a separate descriptor so application output cannot become a stage record.
export function beginStage(stage) {
  const start = performance.now()
  function report(event) {
    if (process.env.PLUMEGO_UPGRADE_FD === '3') writeSync(3, JSON.stringify(event) + '\n')
  }
  report({ started: stage })
  return evidence => {
    assert.equal(evidence.stage, stage)
    report({ ...evidence, ms: Math.round(performance.now() - start) })
  }
}

// Read the module graph in the consumer, including the effective source path.
export function consumerStage(cwd, stage, pin, commit, data, env) {
  const selected = JSON.parse(execFileSync('go', ['list', '-mod=readonly', '-m', '-json', modulePath],
    { cwd, env: { ...env, GOWORK: 'off' }, encoding: 'utf8' }))
  const candidate = stage === 'candidate' || stage === 'missing-database'
  const archive = candidate && process.env.PLUMEGO_UPGRADE_ARCHIVE
  if (archive) {
    assert.equal(archive, archiveVersion(revision('HEAD')))
    verifySelection(selected, archive)
  } else if (candidate) {
    assert.equal(selected.Path, modulePath)
    assert.equal(selected.Version, pin)
    assert.ok(selected.Replace?.Dir)
    assert.equal(resolve(selected.Replace.Dir), resolve(process.env.PLUMEGO_UPGRADE_SNAPSHOT || root))
  } else verifySelection(selected, pin)
  return { stage, pin, data, consumer: commit, selected: selected.Version,
    scenario: archive ? 'archive' : candidate ? 'source-replace' : 'pin', framework: candidate ? revision('HEAD') : pin,
    probe: stage === 'missing-database' ? 'startup-rejected' : 'authorized-http' }
}
