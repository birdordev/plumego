import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { appendFileSync, readFileSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const git = (cwd, ...args) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim()
const head = cwd => git(cwd, 'rev-parse', 'HEAD')

export function stageResult(app, events, status) {
  const stages = events.map(event => event.stage)
  const expected = ['baseline', 'candidate', ...(app === 'cloud-manager' ? ['missing-database'] : []), 'rollback']
  const pin = events[0]?.pin ?? null
  const passed = status === 0 && !!pin && events.every(event => event.pin === pin) &&
    stages.length === expected.length && stages.every((stage, index) => stage === expected[index])
  return { stages, pin, passed }
}

export function compare(previous, current) {
  const baseline = previous.findLast(row => row.app === current.app && row.commit === current.commit &&
    row.pin === current.pin && row.go === current.go && row.passed)
  if (!baseline) return null
  return { framework: baseline.framework, regression: !current.passed, deltaMs: current.ms - baseline.ms }
}

function run(directory, history) {
  assert.ok(directory && history, 'Expected <cases-directory> <history.jsonl>')
  const path = resolve(history)
  const framework = head(root)
  const go = execFileSync('go', ['version'], { encoding: 'utf8' }).trim()
  let previous = []
  try {
    previous = readFileSync(path, 'utf8').split('\n').filter(Boolean).map(line => JSON.parse(line))
  } catch (error) {
    if (error.code !== 'ENOENT') throw error
  }
  const snapshot = mkdtempSync(join(tmpdir(), 'plumego-framework-'))
  try {
    const archive = join(snapshot, 'framework.tar')
    git(root, 'archive', '-o', archive, framework, 'go.mod', 'plumego.go', 'contract', 'core',
      'health', 'log', 'metrics', 'middleware', 'router', 'security', 'store', 'x', 'internal')
    execFileSync('tar', ['-xf', archive], { cwd: snapshot })
    runCases(directory, path, previous, framework, go, snapshot)
  } finally {
    rmSync(snapshot, { recursive: true, force: true })
  }
}

function runCases(directory, path, previous, framework, go, snapshot) {
  for (const [app, script] of [['mini-saas-api', 'mini-saas'], ['cloud-manager', 'cloud-manager']]) {
    const repo = resolve(directory, app)
    const commit = head(repo)
    const start = performance.now()
    const events = []
    const result = spawnSync(process.execPath, [join(root, 'internal/tools', script + '-upgrade.mjs'), repo], {
      cwd: root, stdio: ['ignore', 'inherit', 'inherit', 'pipe'], encoding: 'utf8',
      env: { ...process.env, PLUMEGO_UPGRADE_COMMIT: commit, PLUMEGO_UPGRADE_SNAPSHOT: snapshot, PLUMEGO_UPGRADE_FD: '3' },
    })
    for (const line of (result.output?.[3] || '').split('\n').filter(Boolean)) events.push(JSON.parse(line))
    const summary = stageResult(app, events, result.status)
    const row = { at: new Date().toISOString(), app, commit, framework, go, ...summary,
      passed: summary.passed && head(root) === framework, ms: Math.round(performance.now() - start) }
    row.comparison = compare(previous, row)
    const line = JSON.stringify(row)
    appendFileSync(path, line + '\n', { mode: 0o600 })
    console.log(line)
    if (!row.passed) process.exitCode = 1
  }
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) run(...process.argv.slice(2))
