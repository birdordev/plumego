import assert from 'node:assert/strict'
import test from 'node:test'
import { compare, stageResult } from './upgrade-matrix.mjs'

test('Successful rollback cannot hide a failed candidate or skipped fault probe', () => {
  const stages = ['baseline', 'candidate', 'rollback'].map(stage => ({ stage, pin: 'v1.0.0' }))
  assert.ok(stageResult('mini-saas-api', stages, 0).passed)
  assert.ok(!stageResult('mini-saas-api', stages, 1).passed)
  assert.ok(!stageResult('mini-saas-api', stages.toReversed(), 0).passed)
  assert.ok(!stageResult('cloud-manager', stages, 0).passed)
  stages.splice(2, 0, { stage: 'missing-database', pin: 'v1.0.0' })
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
