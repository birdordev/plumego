import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { appendFileSync, readFileSync, rmSync } from 'node:fs'
import { workspace } from './upgrade-workspace.mjs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { archiveVersion, cleanHead, localProxy } from './local-module.mjs'

const root = fileURLToPath(new URL('../../', import.meta.url))
const git = (cwd, ...args) => execFileSync('git', args, { cwd, encoding: 'utf8' }).trim()
const head = cwd => git(cwd, 'rev-parse', 'HEAD')

export function stageResult(app, events, status, commit, framework, scenario = 'source-replace') {
  const stages = events.map(event => event.stage)
  const expected = ['baseline', 'candidate', ...(app === 'cloud-manager' ? ['missing-database'] : []), 'rollback']
  const pin = events[0]?.pin ?? null
  const data = app === 'cloud-manager' ? 'project-postgres' : 'project-kv'
  const verified = !!commit && !!framework && events.length > 0 && events.every(event => {
    const candidate = event.stage === 'candidate' || event.stage === 'missing-database'
    return event.data === data && event.consumer === commit && event.selected === (candidate && scenario === 'archive' ? archiveVersion(framework) : pin) &&
      event.scenario === (candidate ? scenario : 'pin') &&
      event.framework === (candidate ? framework : pin) &&
      event.probe === (event.stage === 'missing-database' ? 'startup-rejected' : 'authorized-http')
  })
  const passed = ['source-replace', 'archive'].includes(scenario) && verified && status === 0 && !!pin && events.every(event => event.pin === pin) &&
    stages.length === expected.length && stages.every((stage, index) => stage === expected[index])
  return { stages, events, pin, passed, data: verified ? data : null }
}

export function compare(previous, current) {
  const baseline = previous.findLast(row => row.app === current.app && row.commit === current.commit &&
    row.scenario === current.scenario && row.pin === current.pin && row.data === current.data && row.go === current.go && row.passed)
  if (!baseline) return null
  return { framework: baseline.framework, regression: !current.passed, deltaMs: current.ms - baseline.ms }
}

const cases = [['mini-saas-api', 'mini-saas'], ['cloud-manager', 'cloud-manager']]

const runs = ['source-replace', 'archive'].flatMap(scenario => cases.map(([app, script]) => ({ app, script, scenario })))

export function review(history, framework, go, commits) {
  const latest = history.at(-1)
  if (!latest?.batch || typeof latest.batch !== 'string') return { passed: false, reason: 'missing-batch' }
  const batch = history.filter(row => row.batch === latest.batch)
  if (history.slice(-batch.length).some(row => row.batch !== latest.batch)) {
    return { passed: false, reason: 'interleaved-batch' }
  }
  const applications = runs.map(({ app, scenario }, i) => {
    const row = batch[i]
    if (row?.app !== app || row.scenario !== scenario) return { app, passed: false, reason: 'missing-stage-record' }
    if (row.framework !== framework || row.go !== go || row.commit !== commits[app]) {
      return { app, passed: false, reason: 'revision-or-toolchain' }
    }
    if (!Array.isArray(row.stages)) return { app, passed: false, reason: 'missing-stages' }
    const events = Array.isArray(row.events) ? row.events : []
    const result = stageResult(app, events, 0, row.commit, framework, scenario)
    const passed = row.pin === batch.find(x => x.app === app).pin && row.passed === true && result.passed && result.pin === row.pin && row.data === result.data &&
      row.stages.length === result.stages.length && row.stages.every((stage, i) => stage === result.stages[i])
    return { app, scenario, passed, rollback: row.stages.at(-1) === 'rollback' }
  })
  return { framework, passed: batch.length === runs.length && applications.every(row => row.passed), applications }
}

async function run(directory, history, mode) {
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
  const batch = randomUUID()
  for (const entry of runs) {
    const { app } = entry
    const row = await runCase(entry, resolve(directory, app), commits[app], framework, go, previous)
    row.batch = batch
    row.comparison = compare(previous, row)
    const line = JSON.stringify(row)
    appendFileSync(path, line + '\n', { mode: 0o600 })
    console.log(line)
    if (!row.passed) process.exitCode = 1
  }
}

function prepare(dir, scenario, framework) {
  if (scenario === 'archive') {
    const proxy = localProxy(dir)
    return { ...proxy.env, PLUMEGO_UPGRADE_ARCHIVE: proxy.publish(framework), PLUMEGO_UPGRADE_SNAPSHOT: '' }
  }
  const archive = join(dir, 'framework.tar')
  git(root, 'archive', '-o', archive, framework, 'go.mod', 'plumego.go', 'contract', 'core',
    'health', 'log', 'metrics', 'middleware', 'router', 'security', 'store', 'x', 'internal')
  execFileSync('tar', ['-xf', archive], { cwd: dir })
  rmSync(archive)
  return { ...process.env, PLUMEGO_UPGRADE_ARCHIVE: '', PLUMEGO_UPGRADE_SNAPSHOT: dir }
}

async function runCase({ app, script, scenario }, repo, commit, framework, go, previous) {
  const row = { at: new Date().toISOString(), app, scenario, commit, framework, go, passed: false, status: 'blocked' }
  const last = previous.findLast(item => item.app === app && item.scenario === scenario && item.peakKiB > 0)
  const budget = Math.max(app === 'cloud-manager' ? 2048 : 512, Math.ceil((last?.peakKiB ?? 0) / 1024))
  let work
  let phase = 'preflight'
  try {
    work = workspace(app, budget)
    phase = 'prepare'
    const env = prepare(work.dir, scenario, framework)
    if (app === 'cloud-manager') execFileSync('docker', ['image', 'inspect', 'postgres:17-alpine'], { stdio: 'ignore' })
    phase = 'setup'
    const result = spawnSync(process.execPath, [join(root, 'internal/tools', script + '-upgrade.mjs'), repo], {
      cwd: root, stdio: ['ignore', 'inherit', 'inherit', 'pipe'], encoding: 'utf8',
      env: { ...env, ...work.env, PLUMEGO_UPGRADE_COMMIT: commit, PLUMEGO_UPGRADE_FD: '3' },
    })
    const events = []
    let pending
    for (const line of (result.output?.[3] || '').split('\n').filter(Boolean)) {
      const event = JSON.parse(line)
      if (event.started) {
        if (pending) row.firstFailure ??= pending
        pending = event.started
      } else {
        assert.equal(event.stage, pending)
        events.push(event)
        pending = undefined
      }
    }
    const summary = stageResult(app, events, result.status, commit, framework, scenario)
    Object.assign(row, summary)
    row.passed = row.passed && !row.firstFailure && !pending && head(root) === framework
    row.status = row.passed ? 'passed' : result.error?.code === 'ENOENT' ? 'blocked' : 'failed'
    if (!row.passed) row.firstFailure ??= pending || (events.length ? 'verification' : phase)
  } catch (error) {
    row.passed = false
    row.firstFailure = error.cause === 'disk-space' ? 'disk-space' : phase
    console.error(app, scenario, row.firstFailure, error.code ?? error.name)
  } finally {
    if (work) {
      try { Object.assign(row, await work.close()) } catch (error) {
        row.cleanupError = error.code ?? error.name
        row.firstFailure ??= 'cleanup'
        row.passed = false
        row.status = 'failed'
      }
    }
  }
  return row
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) await run(...process.argv.slice(2))
