import assert from 'node:assert/strict'
import test from 'node:test'
import { compare, review, stageResult } from './upgrade-matrix.mjs'

function evidence({ stages, commit, data, pin, framework }) {
  return stages.map(stage => {
    const candidate = ['candidate', 'missing-database'].includes(stage)
    return { stage, pin, data, consumer: commit, selected: pin, scenario: candidate ? 'source-replace' : 'pin',
      framework: candidate ? framework : pin, probe: stage === 'missing-database' ? 'startup-rejected' : 'authorized-http' }
  })
}

test('Successful rollback cannot hide a failed candidate or skipped fault probe', () => {
  const stages = evidence({ stages: ['baseline', 'candidate', 'rollback'], pin: 'v1.0.0', data: 'project-kv', commit: 'app', framework: 'candidate' })
  const result = (app, events, code) => stageResult(app, events, code, 'app', 'candidate')
  assert.ok(result('mini-saas-api', stages, 0).passed)
  assert.ok(!result('mini-saas-api', stages, 1).passed)
  assert.ok(!result('mini-saas-api', stages.toReversed(), 0).passed)
  assert.ok(!result('cloud-manager', stages, 0).passed)
  for (const event of stages) event.data = 'project-postgres'
  stages.splice(2, 0, { ...stages[1], stage: 'missing-database', probe: 'startup-rejected' })
  assert.ok(result('cloud-manager', stages, 0).passed)
  stages[3].pin = 'v1.1.0'
  assert.ok(!result('cloud-manager', stages, 0).passed)
})

test('Compare only matching app revisions, dependencies and toolchains', () => {
  const base = { app: 'mini-saas-api', commit: 'app1', framework: 'one', pin: 'v1.0.0', go: 'go1', passed: true, ms: 40 }
  const next = { ...base, framework: 'two', passed: false, ms: 60 }
  assert.deepEqual(compare([base, next], next), { framework: 'one', regression: true, deltaMs: 20 })
  for (const key of ['app', 'commit', 'pin', 'go']) assert.equal(compare([base], { ...next, [key]: 'other' }), null)
})

test('Review requires a single complete latest batch for current application heads', () => {
  const commits = { 'mini-saas-api': 'a', 'cloud-manager': 'b' }
  const run = rows => review(rows, 'framework', 'go', commits)
  const base = { scenario: 'source-replace', framework: 'framework', batch: 'one', pin: 'v1.0.0', go: 'go', passed: true }
  const api = { ...base, data: 'project-kv', app: 'mini-saas-api', commit: 'a', stages: ['baseline', 'candidate', 'rollback'] }
  const cloud = { ...base, data: 'project-postgres', app: 'cloud-manager', commit: 'b', stages: ['baseline', 'candidate', 'missing-database', 'rollback'] }
  api.events = evidence(api)
  cloud.events = evidence(cloud)
  function archive(row) {
    const copy = structuredClone(row)
    copy.scenario = 'archive'
    for (const event of copy.events) {
      if (event.scenario !== 'source-replace') continue
      event.scenario = 'archive'
      event.selected = 'v0.0.0-local.gframework'
    }
    return copy
  }
  const extra = [archive(api), archive(cloud)]
  const complete = [api, cloud, ...extra]
  assert.equal(run(complete).passed, true)
  assert.equal(run([api, cloud]).passed, false)
  assert.equal(run([api, cloud, api, cloud]).passed, false)
  assert.equal(run([...complete, extra[0]]).passed, false)
  assert.equal(run([api, cloud, ...extra.toReversed()]).passed, false)
  assert.equal(run([api, cloud, extra[0], { ...extra[1], batch: 'old' }]).passed, false)
  for (const key of ['selected', 'consumer', 'framework', 'probe', 'scenario']) {
    const copy = structuredClone(api)
    copy.events[1][key] = 'wrong'
    assert.equal(run([copy, cloud, ...extra]).passed, false, key)
  }
  const failedAttempt = complete.map((row, i) => ({ ...row, batch: 'two', passed: i !== 3 }))
  assert.equal(run([api, cloud, ...failedAttempt]).passed, false)
  assert.equal(run([...failedAttempt, ...complete]).passed, true)
  assert.equal(run([api, cloud, { ...api, batch: 'other', framework: 'old' }]).passed, false)
  for (const rows of [[], [api], [api, { ...cloud, data: undefined }], [{ ...api, data: 'project-postgres' }, cloud], [api, cloud, cloud], [api, cloud, { ...api, batch: 'two' }],
    [api, { ...cloud, commit: 'old' }], [api, { ...cloud, go: 'old' }],
    [api, { ...cloud, stages: api.stages }], [api, { ...cloud, batch: undefined }]]) {
    assert.equal(run([...rows, ...extra]).passed, false)
  }
  const failed = run([api, { ...cloud, passed: false, stages: ['baseline', 'rollback'] }, ...extra])
  assert.equal(failed.applications[1].rollback, true)
  assert.equal(failed.passed, false)
})

test('Archive selection must match the candidate and cannot borrow source results', () => {
  const row = { commit: 'app', framework: 'candidate', data: 'project-kv', pin: 'v1.0.0',
    stages: ['baseline', 'candidate', 'rollback'] }
  const check = events => stageResult('mini-saas-api', events, 0, row.commit, row.framework, 'archive').passed
  const events = evidence(row)
  assert.equal(check(events), false)
  events[1].scenario = 'archive'
  events[1].selected = 'v0.0.0-local.gcandidate'
  assert.equal(check(events), true)
  for (const [index, value] of [[1, row.pin], [1, 'v0.0.0-local.gother'], [2, 'v0.0.0-local.gcandidate']]) {
    const changed = structuredClone(events)
    changed[index].selected = value
    assert.equal(check(changed), false)
  }
})

test('Temporary space includes headroom and cannot fall below the measured budget', async () => {
  const { checkSpace } = await import('./upgrade-workspace.mjs')
  const mib = 1024 ** 2
  assert.throws(() => checkSpace(100 * mib, 100), /Insufficient/)
  assert.throws(() => checkSpace(1024 * mib, 1024), /Insufficient/)
  assert.equal(checkSpace(2048 * mib, 1024), 1536)
})

test('a consumer go.mod is visible and scratch files are removed on close', async () => {
  const { workspace } = await import('./upgrade-workspace.mjs')
  const { execFileSync } = await import('node:child_process')
  const { existsSync, writeFileSync } = await import('node:fs')
  const { join } = await import('node:path')
  const work = workspace('module-test', 1)
  try {
    writeFileSync(join(work.dir, 'go.mod'), 'module example.org/contract\n\ngo 1.26.0\n')
    const mod = execFileSync('go', ['list', '-m'], {
      cwd: work.dir, env: { ...process.env, ...work.env, GOWORK: 'off', GOPROXY: 'off' }, encoding: 'utf8',
    })
    assert.equal(mod.trim(), 'example.org/contract')
  } finally {
    await work.close()
  }
  assert.ok(!existsSync(work.dir))
})
