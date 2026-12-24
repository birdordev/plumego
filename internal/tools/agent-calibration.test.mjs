import assert from 'node:assert/strict'
import test from 'node:test'
import { schedule } from './agent-benchmark.mjs'
import { summarize, report } from './agent-calibration.mjs'

test('Calibration retains failures, missing costs and repeat checks', () => {
  const plan = schedule('calibration', 'seed')
  assert.equal(plan.length, 30)
  const calls = plan.map(({id}) => ({id, start: 10, end: 100, kind: 'go test', status: 0, bytes: 10}))
  calls.push({...calls[0], start: 100, end: 180011, kind: 'make gates', status: 1})
  const results = plan.map(({id}) => ({id, tokens: null, cost: null, first: false, final: false,
    seconds: 0.09, critical: false, interventions: 0, unrelatedFiles: 0}))
  assert.throws(() => report('seed', calls, results), /duration mismatch/)
  results[0].seconds = 180.001
  results[0].final = results[1].final = true
  const data = report('seed', calls, results.reverse())
  assert.equal(data.groups.A.runs, 15)
  assert.equal(data.groups.B.costPerSuccess, null)
  assert.equal(data.targetMet, null)
  assert.deepEqual(data.pairedDelta.calls, {
    median: 0, higherB: Number(plan[0].group === 'B'), lowerB: Number(plan[0].group === 'A'), equal: 14,
  })
  assert.equal(data.groups.A.withinBudgetPassed + data.groups.B.withinBudgetPassed, 1)
  assert.equal(data.groups.A.overBudget + data.groups.B.overBudget, 1)
  assert.equal(data.rows[0].checkMs, 180001)
  assert.equal(data.rows[0].extraChecks, 1)
  assert.equal(data.rows[0].failedChecks, 1)
  assert.ok(data.rows[0].overBudget)
  assert.throws(() => summarize(plan, calls.slice(2)), /Missing trace/)
  assert.throws(() => summarize(plan, [{...calls[0], end: 0}]), /duration/)
})

test('Repeated gates are counted chronologically and command limits are inclusive', () => {
  const plan = [{id: 'run'}]
  const events = Array.from({length: 10}, (_, i) => ({
    id: 'run', start: i * 10, end: i * 10 + i + 1, kind: 'make gates', bytes: 1, status: 0,
  }))
  const [row] = summarize(plan, events.reverse())
  assert.equal(row.repeatGateMs, 54)
  assert.equal(row.overBudget, false)
  events.push({...events[0], start: 100, end: 101})
  assert.equal(summarize(plan, events)[0].overBudget, true)
})
