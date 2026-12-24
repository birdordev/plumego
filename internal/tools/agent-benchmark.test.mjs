import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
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
  const improved = rows.map(r => ({ ...r, first: r.final && r.id.includes('-B-') }))
  assert.equal(score(plan, improved).targetMet, true)
  improved.find(r => !r.final && r.id.includes('-B-')).critical = true
  assert.equal(score(plan, improved).targetMet, false)
})

test('Counts must be integers, seeds isolate trials, and first-pass results may regress', () => {
  const plan = schedule('pilot', 'trial-A')
  const rows = plan.map(({ id }) => ({
    id, first: true, final: false, critical: false, seconds: 1, tokens: 1,
    cost: 0, interventions: 0, unrelatedFiles: 0,
  }))
  assert.equal(score(plan, rows).A.first, 1)
  assert.equal(score(plan, rows).A.final, 0)
  assert.throws(() => score(schedule('pilot', 'trial-B'), rows))
  rows[0].tokens = 0.5
  assert.throws(() => score(plan, rows))
})

test('Full trials run five rounds per group and task with independent checks and fault injection', () => {
  const rows = schedule('full', 'check')
  assert.equal(new Set(rows.map(r => r.id)).size, 200)
  const read = path => readFileSync(new URL(path, import.meta.url), 'utf8')
  for (let i = 1; i <= 20; i++) {
    const task = rows.filter(r => r.taskNumber === i)
    for (const group of ['A', 'B']) {
      const repeats = task.filter(r => r.group === group).map(r => r.repeat)
      assert.deepEqual(repeats.sort(), [1, 2, 3, 4, 5])
    }
    if (i <= 5) continue
    const dir = './testdata/agent/' + i + '/'
    const spec = JSON.parse(read(dir + 'task.json'))
    assert.ok(spec.desc && spec.from && spec.from !== spec.to)
    const code = read([7, 12, 20].includes(i)
      ? '../../reference/with-sql/internal/orders/orders.go' : dir + 'solution.go')
    assert.equal(code.split(spec.from).length, 2, 'Fault injection point changed for task ' + i)
    assert.ok(read(dir + 'acceptance_test.go').includes('func TestAcceptance' + i + '('))
  }
})
