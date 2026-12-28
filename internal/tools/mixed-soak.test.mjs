import assert from 'node:assert/strict'
import { test } from 'node:test'
import { compare, summarize } from './mixed-soak.mjs'

function log() {
  const samples = Array.from({ length: 120 }, (_, i) => {
    const elapsed = i === 119 ? '1h0m0.002s' : Math.floor((i+1)/2) + 'm' + (i % 2 ? '0' : '30') + 's'
    return 'elapsed=' + elapsed + ' requests=' + (i+1)*360 + ' heap_bytes=' + (i === 10 ? 1234 : 1010) +
      ' baseline_bytes=1000 goroutines=12 baseline_goroutines=10'
  })
  return ['=== RUN   TestMixedSoak', ...samples, '--- PASS: TestMixedSoak (3600.02s)', 'PASS', 'ok  sample 3600s'].join('\n')
}

test('an hour retains the worst observation even when final memory recovered', () => {
  const summary = summarize(log())
  assert.equal(summary.elapsedMs, 3600002)
  assert.equal(summary.peakHeapGrowth, 234)
  assert.equal(summary.peakGoroutineGrowth, 2)
  assert.equal(summary.items, 14400)
  assert.equal(summary.maxGapMs, 30002)
})

test('partial, duplicate, stalled and inconsistent evidence fails closed', () => {
  for (const text of [log().replace('PASS:', 'FAIL:'), log().slice(0, -30), log() + '\n' + log(),
    log().replace('1h0m0.002s','59m59s'), log().replace('1h0m0.002s','1h1m0s'),
    log().replace('baseline_bytes=1000','baseline_bytes=1'), log().replace('requests=360','requests=359'),
    log().replace('heap_bytes=1010','heap_bytes=-1')]) assert.throws(() => summarize(text))
})

test('scheduled pace and retained resources have independent budgets', () => {
  const base = { workload: 'http-sqlite-v1', ...summarize(log()) }
  assert.deepEqual(compare(base, base), [])
  assert.throws(() => compare(base, {}))
  assert.deepEqual(compare({ ...base, elapsedMs: 3900000, peakHeapGrowth: 3<<20, peakGoroutineGrowth: 7 }, base),
    ['request pace', 'heap growth', 'goroutine growth'])
})
