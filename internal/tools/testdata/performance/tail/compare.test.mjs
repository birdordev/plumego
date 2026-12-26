import assert from 'node:assert/strict'
import test from 'node:test'
import { summarize } from './compare.mjs'

function samples() {
  const run = { Go: 'go1.26', Platform: 'linux/arm64', P: 4, Rate: 800, Size: 4096, Known: true, Limit: 96,
    Offered: 10000, Completed: 10000, Dropped: 0, Failed: 0,
    Server: { Allocated: 50000000, GCSeconds: 0.02, GC: 5, AfterTwoGC: 2400000,
      PauseP99UpperSeconds: 0.001, SchedulerP99UpperSeconds: 0.002 },
    P95NS: 10, P99NS: 20, P999NS: 40, LaunchP99NS: 5, WireBytes: 53, RPS: 800 }
  return Array.from({ length: 4 }, () => structuredClone({ base: run, candidate: { ...run, Server: { ...run.Server }, P999NS: 30 } }))
}

test('only compare matched schedules with all arrivals accounted for', () => {
  const pairs = samples()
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

test('server cost budgets use successful requests and keep zero-sample rounds', () => {
  const pairs = samples()
  pairs[0].base.Server.GCSeconds = 0
  pairs[0].candidate.Server.PauseP99UpperSeconds = 0
  const budgets = { AllocatedBytesPerRequest: 5000, GCNSPerRequest: 1999, GCCycles: 5,
    AfterTwoGCBytes: 2400000, PauseP99UpperNS: 1000000, SchedulerP99UpperNS: 2000000 }
  const { summary, failures } = summarize(pairs, budgets)
  assert.deepEqual(failures, [{ metric: 'GCNSPerRequest', limit: 1999, observed: 2000 }])
  assert.equal(summary.GCNSPerRequest.pairedRatio, null)
  assert.equal(summary.AllocatedBytesPerRequest.candidate, 5000)
  assert.equal(summary.PauseP99UpperNS.candidate, 1000000)
  assert.equal(summary.SchedulerP99UpperNS.candidate, 2000000)
})

test('reject invalid raw counters even if the totals balance', () => {
  const pairs = samples()
  pairs[0].candidate.Server.GCSeconds = null
  assert.throws(() => summarize(pairs), /Invalid Server.GCSeconds/)
  pairs[1].candidate.Failed = -1
  pairs[1].candidate.Completed++
  assert.throws(() => summarize(pairs), /Invalid Failed/)
  assert.throws(() => summarize(pairs, []), /budget object/)
})

test('require matching workloads and exactly one observation per successful request', () => {
  const pairs = samples()
  pairs[0].base.Observed = true
  assert.throws(() => summarize(pairs), /Mismatched Observed/)
  for (const pair of pairs) {
    for (const run of Object.values(pair)) {
      run.Observed = true
      run.Server.Observations = run.Completed
    }
  }
  assert.deepEqual(summarize(pairs).failures, [])
  pairs[1].candidate.Server.Observations--
  assert.deepEqual(summarize(pairs), { failures: [
    { round: 2, side: 'candidate', observations: 9999, completed: 10000 },
  ], summary: null })
})
