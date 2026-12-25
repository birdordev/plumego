import assert from 'node:assert/strict'
import test from 'node:test'
import { attachUsage, extract } from './agent-usage.mjs'
import { schedule, score } from './agent-benchmark.mjs'

const plan = schedule('pair', 'test')
const metrics = plan.map(({ id, group }) => ({
  id, usageTurns: 2, tokens: null, cost: null, seconds: 3, interventions: 0,
  unrelatedFiles: 0, first: false, final: group === 'B', critical: false,
}))
const lines = rows => rows.map(r => JSON.stringify(r)).join('\n')
const turn = { type: 'turn.completed', usage: { input_tokens: 15, cached_input_tokens: 7, output_tokens: 5 } }
const events = metrics.flatMap(m => extract(m.id, 'fixture-v1', lines([
  { type: 'item.completed', text: 'private' }, turn, turn,
])))

test('Host extraction drops content and counts cached input once, including retries and failures', () => {
  assert.ok(!lines(events).includes('private'))
  const rows = attachUsage(metrics, lines(events.toReversed()))
  const { A, B, targetMet } = score(plan, rows)
  assert.equal(targetMet, null)
  assert.equal(A.tokens, 40)
  assert.equal(A.tokensPerSuccess, null)
  assert.equal(B.tokensPerSuccess, 40)
  assert.equal(B.costPerSuccess, null)
  assert.deepEqual(B.usage, { turns: 2, input: 30, cached: 14, output: 10, usdMicros: null })
  const billed = events.map(e => ({ ...e, usdMicros: 1000 }))
  const measured = score(plan, attachUsage(metrics, lines(billed)))
  assert.equal(measured.B.costPerSuccess, 0.002)
  assert.equal(measured.A.usage.usdMicros, 2000)
  billed[0].usdMicros = null
  assert.equal(attachUsage(metrics, lines(billed))[0].cost, null)
  rows[0].tokens++
  assert.throws(() => score(plan, rows), /Inconsistent/)
})

test('Reject truncated, ambiguous or conflicting usage without reporting source content', () => {
  for (const patch of [{ turn: 2 }, { turn: 3 }, { turn: -1 }, { model: 'other' },
    { input: 1 }, { output: 0.5 }, { cached: null }, { usdMicros: -1 },
    { input: Number.MAX_SAFE_INTEGER }, { id: 'private' }, { text: 'private' }]) {
    assert.throws(() => attachUsage(metrics, lines(events.with(0, { ...events[0], ...patch }))),
      error => !error.message.includes('private'))
  }
  assert.throws(() => attachUsage(metrics, lines(events.slice(1))), /Incomplete/)
  assert.throws(() => attachUsage(metrics.map(m => ({ ...m, cost: 0 })), lines(events)), /Conflicting/)
  for (const stream of ['private', '', lines([turn, { type: 'turn.started' }]),
    lines([turn, { type: 'thread.started' }]), lines([turn, { type: 'turn.failed' }]), lines([{ type: 'turn.completed' }])]) {
    assert.throws(() => extract(metrics[0].id, 'fixture-v1', stream), e => !e.message.includes('private'))
  }
})
