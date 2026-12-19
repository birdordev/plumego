import assert from 'node:assert/strict'
import { test } from 'node:test'
import { schedule, score } from './agent-benchmark.mjs'

test('paired trials include failed attempts in cost and reject partial evidence', () => {
  const plan = schedule('pilot', 'seed')
  assert.equal(plan.length, 30)
  assert.deepEqual(plan, schedule('pilot', 'seed'))
  assert.equal(schedule('full', 'seed').length, 200)
  const rows = plan.map(({ id, repeat }) => ({
    id, first: false, final: repeat !== 1, cost: 2, seconds: 1,
    tokens: 100, interventions: 0, unrelatedFiles: 0, critical: false,
  }))
  assert.equal(score(plan, rows).A.costPerSuccess, 3)
  assert.throws(() => score(plan, rows.slice(1)))
  assert.throws(() => score(plan, rows.with(1, rows[0])))
  const allFailed = rows.map(r => ({ ...r, final: false }))
  assert.equal(score(plan, allFailed).B.costPerSuccess, null)
  const improved = rows.map(r => ({ ...r, first: r.final && r.id.endsWith('-B') }))
  assert.equal(score(plan, improved).targetMet, true)
  improved.find(r => !r.final && r.id.endsWith('-B')).critical = true
  assert.equal(score(plan, improved).targetMet, false)
})
