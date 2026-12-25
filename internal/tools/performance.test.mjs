import assert from 'node:assert/strict'
import test from 'node:test'
import { compare, parse } from './performance.mjs'

test('rejects incomplete trials and separates transient spikes from repeated regressions', () => {
  const lines = ['Dispatch/1', 'Dispatch/4096', 'Dispatch/mixed', 'Chain/JSON', 'Chain/Route', 'Chain/ID',
    'Chain/ContextID', 'Chain/Timeout', 'Chain/Gzip', 'Observe']
    .map(name => 'Benchmark' + name + '-4 100 100.0 ns/op 368 B/op 2 allocs/op')
  assert.throws(() => parse(lines.slice(1).join('\n')))
  const sample = () => parse(lines.join('\n'))
  const pairs = Array.from({ length: 10 }, () => ({ base: sample(), candidate: sample() }))
  const heap = Array(5).fill(50000)
  pairs[0].candidate['BenchmarkDispatch/1'].ns = 999
  assert.deepEqual(compare(pairs, heap).failures, [])
  for (const pair of pairs) {
    pair.candidate['BenchmarkDispatch/1'].allocs = 3
    pair.candidate['BenchmarkDispatch/4096'].ns = 121
  }
  assert.deepEqual(compare(pairs, heap.fill(300000)).failures,
    ['retained heap', 'hot allocations', 'BenchmarkDispatch/4096'])
})

test('hot dispatch allows five percent latency growth but rejects persistent excess', () => {
  const trial = ns => ({ 'BenchmarkDispatch/1': { ns, bytes: 368, allocs: 2 } })
  const pairs = Array.from({ length: 10 }, () => ({ base: trial(100), candidate: trial(105) }))
  const heap = Array(5).fill(50000)
  assert.deepEqual(compare(pairs, heap).failures, [])
  for (const pair of pairs) pair.candidate = trial(106)
  assert.deepEqual(compare(pairs, heap).failures, ['BenchmarkDispatch/1'])
  assert.throws(() => compare(pairs.slice(1), heap))
})
