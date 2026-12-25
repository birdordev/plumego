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
  assert.equal(score(plan, improved).targetMet, null)
  improved.find(r => !r.final && r.id.includes('-B-')).critical = true
  assert.equal(score(plan, improved).B.critical, 1)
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

test('Match by task and repeat, count unassisted repairs, and preserve regressions', () => {
  const plan = schedule('pilot', 'pairs')
  const rows = plan.map(({ id, group, repeat }) => ({
    id, first: group === 'A', final: repeat === 1 || (repeat === 2 && group === 'B'),
    tokens: 20, seconds: 1, interventions: repeat === 2 ? 1 : 0,
    critical: false, cost: 1, unrelatedFiles: 0,
  })).reverse()
  const report = score(plan, rows)
  assert.deepEqual(report.paired.first, { both: 0, onlyA: 15, onlyB: 0, neither: 0 })
  assert.deepEqual(report.paired.final, { both: 5, onlyA: 0, onlyB: 5, neither: 5 })
  assert.equal(report.byTask[0].paired.final.onlyB, 1)
  assert.equal(report.A.autonomousRecoveryRate, null)
  assert.equal(report.A.regressions, 10)
  assert.equal(report.B.autonomousRecoveryRate, 1 / 3)
  assert.equal(report.B.tokensPerSuccess, 30)
  assert.equal(score(plan, rows.map(row => ({ ...row, final: false }))).A.tokensPerSuccess, null)
})

test('A single real pair reports unknown usage without inferring savings', () => {
  const plan = schedule('pair', 'adoption-27ce')
  assert.deepEqual(plan.map(row => row.taskNumber), [2, 2])
  const results = plan.map(({ id, group }) => ({
    id, first: group === 'B', final: true, critical: false, tokens: null, cost: null,
    seconds: 1, interventions: 0, unrelatedFiles: 0,
  }))
  const report = score(plan, results)
  assert.equal(report.targetMet, null)
  assert.equal(report.paired.first.onlyB, 1)
  assert.equal(report.A.tokensPerSuccess, null)
  assert.equal(report.B.costPerSuccess, null)
  const pilot = schedule('pilot', 'real')
  assert.throws(() => score(pilot, pilot.map(({ id }) => ({ ...results[0], id }))), /tokens/)
})

test('Maintenance schedules keep five matched tasks independent of the metered full suite', () => {
  for (const [mode, repeats] of [['maintenance', 1], ['maintenance30', 3]]) {
    const plan = schedule(mode, 'maintenance-test')
    assert.equal(new Set(plan.map(row => row.id)).size, 10 * repeats)
    for (const id of [9, 16, 20, 21, 22]) {
      for (let repeat = 1; repeat <= repeats; repeat++) {
        const pair = plan.filter(row => row.taskNumber === id && row.repeat === repeat)
        assert.deepEqual(pair.map(row => row.group).sort(), ['A', 'B'])
        assert.equal(pair[0].task, pair[1].task)
      }
    }
    const samples = plan.map(({id}) => ({
      id, first: true, final: false, seconds: 0, tokens: null, cost: null,
      critical: false, interventions: 0, unrelatedFiles: 0,
    }))
    const report = score(plan, samples)
    assert.equal(report.targetMet, null)
    assert.equal(report.A.regressions, 5 * repeats)
    assert.throws(() => score(plan, samples.slice(1)))
  }
})

test('Only complete explicitly measured full runs support a decision', () => {
  const plan = schedule('full', 'decision')
  const rows = plan.map(({ id, group, taskNumber }) => ({
    id, usage: { model: 'fixture-1', input: 80, cached: 20, output: 20, turns: 1, usdMicros: 1000000 }, simulate: false, first: group === 'B' || taskNumber > 2, final: true,
    critical: false, seconds: 10, tokens: 100, cost: 1, interventions: 0, unrelatedFiles: 0,
  }))
  const decision = () => score(plan, rows).targetMet
  assert.equal(decision(), true)
  const b = rows.find(row => row.id.includes('-B-'))
  b.simulate = true
  assert.equal(decision(), null)
  delete b.simulate
  assert.equal(decision(), null)
  b.simulate = false
  b.critical = true
  b.final = false
  assert.equal(decision(), false)
  b.critical = false
  for (const row of rows) {
    row.first = true
    if (row.id.includes('-B-')) {
      row.cost = 0.5
      row.usage.usdMicros = 500000
    }
  }
  assert.equal(decision(), false)
  b.final = true
  assert.equal(decision(), true)
  for (const row of rows) {
    row.usage.usdMicros = row.id.includes('-B-') ? 4 : 5
    row.cost = row.usage.usdMicros / 1e6
  }
  assert.equal(decision(), true)
  b.usage.usdMicros++
  b.cost = b.usage.usdMicros / 1e6
  assert.equal(decision(), false)
  delete b.usage
  assert.equal(decision(), null)
})
