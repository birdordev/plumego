import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { appendFileSync, readFileSync, mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { cleanHead } from './local-module.mjs'

const root = fileURLToPath(new URL('../../', import.meta.url))
const git = (cwd, ...args) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim()
const head = cwd => git(cwd, 'rev-parse', 'HEAD')

export function stageResult(app, events, status, commit, framework) {
  const stages = events.map(event => event.stage)
  const expected = ['baseline', 'candidate', ...(app === 'cloud-manager' ? ['missing-database'] : []), 'rollback']
  const pin = events[0]?.pin ?? null
  const data = app === 'cloud-manager' ? 'project-postgres' : 'project-kv'
  const verified = !!commit && !!framework && events.length > 0 && events.every(event => {
    const candidate = event.stage === 'candidate' || event.stage === 'missing-database'
    return event.data === data && event.consumer === commit && event.selected === pin &&
      event.scenario === (candidate ? 'source-replace' : 'pin') &&
      event.framework === (candidate ? framework : pin) &&
      event.probe === (event.stage === 'missing-database' ? 'startup-rejected' : 'authorized-http')
  })
  const passed = verified && status === 0 && !!pin && events.every(event => event.pin === pin) &&
    stages.length === expected.length && stages.every((stage, index) => stage === expected[index])
  return { stages, events, pin, passed, data: verified ? data : null }
}

export function compare(previous, current) {
  const baseline = previous.findLast(row => row.app === current.app && row.commit === current.commit &&
    row.pin === current.pin && row.data === current.data && row.go === current.go && row.passed)
  if (!baseline) return null
  return { framework: baseline.framework, regression: !current.passed, deltaMs: current.ms - baseline.ms }
}

const cases = [['mini-saas-api', 'mini-saas'], ['cloud-manager', 'cloud-manager']]

export function review(history, framework, go, commits) {
  const latest = history.at(-1)
  if (!latest?.batch || typeof latest.batch !== 'string') return { passed: false, reason: 'missing-batch' }
  const batch = history.filter(row => row.batch === latest.batch)
  const applications = cases.map(([app], i) => {
    const row = batch[i]
    if (row?.app !== app) return { app, passed: false, reason: 'missing-stage-record' }
    if (row.framework !== framework || row.go !== go || row.commit !== commits[app]) {
      return { app, passed: false, reason: 'revision-or-toolchain' }
    }
    if (!Array.isArray(row.stages)) return { app, passed: false, reason: 'missing-stages' }
    const events = Array.isArray(row.events) ? row.events : []
    const result = stageResult(app, events, 0, row.commit, framework)
    const passed = row.passed === true && result.passed && result.pin === row.pin && row.data === result.data &&
      row.stages.length === result.stages.length && row.stages.every((stage, i) => stage === result.stages[i])
    return { app, passed, rollback: row.stages.at(-1) === 'rollback' }
  })
  return { framework, passed: batch.length === cases.length && applications.every(row => row.passed), applications }
}

function run(directory, history, mode) {
  assert.ok(mode === undefined || mode === '--review', 'Unknown matrix mode')
  assert.ok(directory && history, 'Expected <cases-directory> <history.jsonl>')
  const path = resolve(history)
  const framework = cleanHead()
  const commits = Object.fromEntries(cases.map(([app]) => {
    const ref = process.env[app === 'cloud-manager' ? 'PLUMEGO_CLOUD_COMMIT' : 'PLUMEGO_MINI_COMMIT'] || 'HEAD'
    return [app, git(resolve(directory, app), 'rev-parse', '--verify', '--end-of-options', ref + '^{commit}')]
  }))
  const go = execFileSync('go', ['version'], { encoding: 'utf8' }).trim()
  let previous = []
  try {
    previous = readFileSync(path, 'utf8').split('\n').filter(Boolean).map(line => JSON.parse(line))
  } catch (error) {
    if (error.code !== 'ENOENT') throw error
  }
  if (mode === '--review') {
    const report = review(previous, framework, go, commits)
    console.log(JSON.stringify(report))
    if (!report.passed) process.exitCode = 1
    return
  }
  const snapshot = mkdtempSync(join(tmpdir(), 'plumego-framework-'))
  try {
    const archive = join(snapshot, 'framework.tar')
    git(root, 'archive', '-o', archive, framework, 'go.mod', 'plumego.go', 'contract', 'core',
      'health', 'log', 'metrics', 'middleware', 'router', 'security', 'store', 'x', 'internal')
    execFileSync('tar', ['-xf', archive], { cwd: snapshot })
    rmSync(archive)
    runCases(directory, path, previous, framework, go, snapshot, commits)
  } finally {
    rmSync(snapshot, { recursive: true, force: true })
  }
}

function runCases(directory, path, previous, framework, go, snapshot, commits) {
  const batch = randomUUID()
  for (const [app, script] of cases) {
    const repo = resolve(directory, app)
    const commit = commits[app]
    const start = performance.now()
    const events = []
    const result = spawnSync(process.execPath, [join(root, 'internal/tools', script + '-upgrade.mjs'), repo], {
      cwd: root, stdio: ['ignore', 'inherit', 'inherit', 'pipe'], encoding: 'utf8',
      env: { ...process.env, PLUMEGO_UPGRADE_COMMIT: commit, PLUMEGO_UPGRADE_SNAPSHOT: snapshot, PLUMEGO_UPGRADE_FD: '3' },
    })
    for (const line of (result.output?.[3] || '').split('\n').filter(Boolean)) events.push(JSON.parse(line))
    const summary = stageResult(app, events, result.status, commit, framework)
    const row = { batch, at: new Date().toISOString(), app, commit, framework, go, ...summary,
      passed: summary.passed && head(root) === framework, ms: Math.round(performance.now() - start) }
    row.comparison = compare(previous, row)
    const line = JSON.stringify(row)
    appendFileSync(path, line + '\n', { mode: 0o600 })
    console.log(line)
    if (!row.passed) process.exitCode = 1
  }
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) run(...process.argv.slice(2))
