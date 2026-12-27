import assert from 'node:assert/strict'
import test from 'node:test'
import { compare, review, stageResult } from './upgrade-matrix.mjs'

test('Successful rollback cannot hide a failed candidate or skipped fault probe', () => {
  const stages = ['baseline', 'candidate', 'rollback'].map(stage => ({ stage, pin: 'v1.0.0', data: 'project-kv' }))
  assert.ok(stageResult('mini-saas-api', stages, 0).passed)
  assert.ok(!stageResult('mini-saas-api', stages, 1).passed)
  assert.ok(!stageResult('mini-saas-api', stages.toReversed(), 0).passed)
  assert.ok(!stageResult('cloud-manager', stages, 0).passed)
  for (const event of stages) event.data = 'project-postgres'
  stages.splice(2, 0, { stage: 'missing-database', pin: 'v1.0.0', data: 'project-postgres' })
  assert.ok(stageResult('cloud-manager', stages, 0).passed)
  stages[3].pin = 'v1.1.0'
  assert.ok(!stageResult('cloud-manager', stages, 0).passed)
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
  const base = { framework: 'framework', batch: 'one', pin: 'v1.0.0', go: 'go', passed: true }
  const api = { ...base, data: 'project-kv', app: 'mini-saas-api', commit: 'a', stages: ['baseline', 'candidate', 'rollback'] }
  const cloud = { ...base, data: 'project-postgres', app: 'cloud-manager', commit: 'b', stages: ['baseline', 'candidate', 'missing-database', 'rollback'] }
  assert.equal(run([api, cloud]).passed, true)
  for (const rows of [[], [api], [api, { ...cloud, data: undefined }], [{ ...api, data: 'project-postgres' }, cloud], [api, cloud, cloud], [api, cloud, { ...api, batch: 'two' }],
    [api, { ...cloud, commit: 'old' }], [api, { ...cloud, go: 'old' }],
    [api, { ...cloud, stages: api.stages }], [api, { ...cloud, batch: undefined }]]) {
    assert.equal(run(rows).passed, false)
  }
  const failed = run([api, { ...cloud, passed: false, stages: ['baseline', 'rollback'] }])
  assert.equal(failed.applications[1].rollback, true)
  assert.equal(failed.passed, false)
})
