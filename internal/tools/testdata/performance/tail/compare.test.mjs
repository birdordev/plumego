import assert from 'node:assert/strict'
import test from 'node:test'
import { summarize } from './compare.mjs'

test('only compare matched schedules with all arrivals accounted for', () => {
  const run = { Go: 'go1.26', Platform: 'linux/arm64', P: 4, Rate: 800, Size: 4096, Known: true, Limit: 96,
    Offered: 10000, Completed: 10000, Dropped: 0, Failed: 0,
    P95NS: 10, P99NS: 20, P999NS: 40, LaunchP99NS: 5, WireBytes: 53, RPS: 800 }
  const pairs = Array.from({ length: 4 }, () => ({ base: run, candidate: { ...run, P999NS: 30 } }))
  assert.equal(summarize(pairs).summary.P999NS.pairedRatio, 0.75)
  assert.deepEqual(summarize(pairs, { P999NS: 30, RPS: 800 }).failures, [])
  assert.equal(summarize(pairs, { P99NS: 19, RPS: 801 }).failures.length, 2)
  assert.throws(() => summarize(pairs, { P999MS: 30 }), /Unknown budget/)
  assert.throws(() => summarize(pairs, { P999NS: -1 }), /positive number/)
  pairs[2].candidate.Completed--
  assert.throws(() => summarize(pairs))
  pairs[2].candidate.Dropped++
  assert.equal(summarize(pairs).summary, null)
  pairs[0].candidate.Rate++
  assert.throws(() => summarize(pairs), /Mismatched Rate/)
})
