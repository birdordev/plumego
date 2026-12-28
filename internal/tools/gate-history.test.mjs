import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gateRecord, trends } from './gate-history.mjs'
import { orderReferences, parseCPU, parseResources, runReferences } from './gate-timing.mjs'

test('duration hints limit stragglers without changing membership or trusting stale paths', () => {
  const modules = ['small', 'medium', 'new', 'large']
  const hints = [{ small: 999, large: 12, medium: 6 }, { small: 1, large: 13, medium: 5, stale: 100 },
    { small: 2, medium: 7, large: 10, new: 'invalid' }]
  assert.deepEqual(orderReferences(modules, hints), ['large', 'medium', 'small', 'new'])
  assert.deepEqual(orderReferences(modules, [null]), modules)
  assert.deepEqual(orderReferences(modules, []), modules)
})

test('bounded workers visit every module exactly once', async () => {
  let active = 0
  let high = 0
  const seen = []
  const status = await runReferences(['a','b','c','d'], 2, async name => {
    seen.push(name)
    high = Math.max(high, ++active)
    await Promise.resolve()
    active--
    return 0
  })
  assert.deepEqual(seen, ['a','b','c','d'])
  assert.equal(high, 2)
  assert.equal(status, 0)
})

test('a failed reference stops admission and drains the running sibling', async () => {
  const seen = []
  const status = await runReferences(['a','b','c'], 2, async name => {
    seen.push(name)
    if (name === 'a') return 7
    await new Promise(resolve => setImmediate(resolve))
    seen.push('drained')
    return 0
  })
  assert.deepEqual(seen, ['a','b','drained'])
  assert.equal(status, 7)
  for (const jobs of [0, 9, 'NaN', '2.5']) {
    await assert.rejects(runReferences(['a'], jobs, assert.fail), /REFERENCE_JOBS/)
  }
  await assert.rejects(runReferences([], 1, assert.fail))
})

test('compare only successful matching profiles, preserving failures and performance evidence', () => {
  const sample = seconds => ({ target: 'go-gates', ...gateRecord(['vet:' + seconds + ':0']), quality: { complex: 2 } })
  const rows = [sample(9), sample(10), sample(11), { ...sample(100), status: 1 },
    { ...sample(90), jobs: 'different' }, { ...sample(13), quality: { complex: 3 } },
    { target: 'performance-tail', status: 1, failures: [{metric: 'P99NS'}] }]
  const [normal, other, tail] = trends(rows)
  assert.equal(normal.previousMedianSeconds, 10)
  assert.deepEqual(normal.warnings, ['duration','complex'])
  assert.equal(other.samples, 1)
  assert.deepEqual(tail.warnings, ['failed'])
  assert.equal(tail.latest.failures[0].metric, 'P99NS')
})

test('process CPU diagnostics keep missing measurements distinct from zero', () => {
  assert.equal(parseCPU('real 6.5\nuser 0.10\nsys 0.25\n'), 350)
  assert.equal(parseCPU('user 1,50\nsys 0,00'), 1500)
  assert.equal(parseCPU('user 0\nsys 0'), 0)
  assert.equal(parseCPU('user 0.1'), null)
})

test('resource diagnostics distinguish zero events from missing counters', () => {
  const sample = parseResources('user 0.04\nsys 0.03\n  3 voluntary context switches\n  12 involuntary context switches\n  0 block input operations\n  7 page faults\n')
  assert.deepEqual(sample, {
    cpuMs: 70, voluntarySwitches: 3, involuntarySwitches: 12,
    blockReads: 0, blockWrites: null, majorFaults: 7,
  })
  assert.equal(parseResources('n/a page faults').majorFaults, null)
})

test('duration history compares disjoint successful windows by stage and profile', () => {
  const sample = (vet, test) => ({ target: 'check', ...gateRecord(['vet:' + vet + ':0', 'test:' + test + ':0']) })
  const rows = Array.from({ length: 100 }, (_, i) => sample(i + 1, 200 - i))
  const recent = Array.from({ length: 100 }, (_, i) => sample(i < 94 ? i + 1 : 150, i < 94 ? 200 - i : 51))
  const [profile, isolated, timed] = trends([
    sample(999, 999), ...rows, ...recent, { ...sample(777, 1), status: 1 },
    { ...sample(777, 1), seconds: 1 }, sample(-1, 10),
    { ...sample(777, 1), stages: { vet: { status: 1, seconds: 778 } } },
    { ...sample(2, 3), cache: 'separate' }, { ...sample(2, 3), timed: !rows[0].timed },
  ])
  const { total, stages, excluded } = profile.durationSeconds
  assert.equal(excluded, 4)
  assert.deepEqual(total.regressions, [])
  assert.deepEqual(stages.vet.baseline, { samples: 100, p50: 50, p95: 95, p99: 99 })
  assert.deepEqual(stages.vet.recent, { samples: 100, p50: 50, p95: 150, p99: 150 })
  assert.deepEqual(stages.vet.regressions, ['p95', 'p99'])
  assert.equal(isolated.samples, 1)
  assert.equal(timed.samples, 1)
})

test('small samples, zero baselines and the exact threshold do not trigger tail alerts', () => {
  const sample = seconds => ({ target: 'check', ...gateRecord(['vet:' + seconds + ':0']) })
  const report = (n, before, after) => trends([
    ...Array(n).fill(sample(before)), ...Array(n).fill(sample(after)),
  ])[0].durationSeconds.total
  assert.deepEqual(report(4, 1, 50).regressions, [])
  assert.deepEqual(report(5, 0, 50).regressions, [])
  assert.deepEqual(report(5, 4, 5).regressions, [])
  assert.deepEqual(report(19, 4, 6).regressions, ['p50'])
  assert.deepEqual(report(20, 4, 6).regressions, ['p50', 'p95'])
  assert.equal(report(99, 4, 6).recent.p99, null)
})
