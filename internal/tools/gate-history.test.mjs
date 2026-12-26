import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gateRecord, trends } from './gate-history.mjs'
import { parseCPU, parseResources, runReferences } from './gate-timing.mjs'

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
