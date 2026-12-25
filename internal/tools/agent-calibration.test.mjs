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

test('Maintenance accounts for evaluator time separately and requires delivery evidence', () => {
  const plan = schedule('maintenance', 'gates')
  const calls = plan.map(({id}) => ({id, start: 0, end: 1000, bytes: 1, status: 0, kind: 'go test'}))
  calls[0].kind = 'make gates'
  const results = plan.map(({id}) => ({
    id, first: true, final: true, critical: false, seconds: 1, interventions: 0,
    tokens: null, cost: null, unrelatedFiles: 0, evidence: {final: {delivery: true, deliveryMs: 3400}},
  }))
  const data = report('gates', calls, results)
  const group = data.groups[plan[0].group]
  assert.equal(group.totals.seconds, 5)
  assert.deepEqual(group.delivery, {passed: 5, missing: 0, ms: 17000, extraGateSessions: 1})
  results[0].evidence.final.delivery = false
  assert.throws(() => report('gates', calls, results), /without delivery/)
  results[0].final = false
  results[0].evidence.final = {reason: 'no-submission'}
  assert.equal(report('gates', calls, results).groups[plan[0].group].delivery.missing, 1)
})

test('Compare measured tokens independently from output bytes and withhold incomplete costs', () => {
  const plan = schedule('calibration', 'usage')
  const calls = plan.map(({ id }) => ({ id, start: 0, end: 1000, bytes: 20, status: 0, kind: 'other' }))
  const results = plan.map(({ id, group }) => ({
    id, tokens: group === 'B' ? 11 : 21, cost: 0.002, seconds: 1, first: true, final: true,
    usage: { model: 'fixture', turns: 1, input: group === 'B' ? 10 : 20, cached: 2, output: 1, usdMicros: 2000 },
    critical: false, unrelatedFiles: 0, interventions: 0,
  }))
  const deltas = () => report('usage', calls, results).pairedDelta
  assert.equal(deltas().bytes.equal, 15)
  assert.equal(deltas().tokens.median, -10)
  assert.equal(deltas().usdMicros.equal, 15)
  results[0].cost = results[0].usage.usdMicros = null
  assert.equal(deltas().usdMicros, undefined)
  assert.equal(deltas().input.lowerB, 15)
})
