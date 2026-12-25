// Compare two compiled probes. Always preserve incomplete runs in the report.
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

function median(values) {
  const sorted = values.toSorted((a, b) => a - b)
  const i = Math.floor(sorted.length / 2)
  return (sorted[i] + sorted[sorted.length - 1 - i]) / 2
}

export function summarize(pairs, budgets = {}) {
  assert.ok(pairs.length >= 4 && pairs.length % 2 === 0, 'Use at least four balanced pairs')
  const first = pairs[0].base
  const failures = []
  for (const [i, pair] of pairs.entries()) {
    for (const side of ['base', 'candidate']) {
      const run = pair[side]
      for (const key of ['Go', 'Platform', 'P', 'Rate', 'Size', 'Known', 'Limit', 'Offered']) {
        assert.notEqual(run[key], undefined)
        assert.equal(run[key], first[key], 'Mismatched ' + key)
      }
      assert.ok(run.Offered >= 10000 && run.Completed + run.Dropped + run.Failed === run.Offered)
      if (run.Dropped || run.Failed) failures.push({ round: i + 1, side, dropped: run.Dropped, failed: run.Failed })
    }
  }
  if (failures.length) return { failures, summary: null }
  const summary = {}
  for (const key of ['P95NS', 'P99NS', 'P999NS', 'RPS', 'LaunchP99NS', 'WireBytes']) {
    const values = side => pairs.map(pair => pair[side][key])
    const a = values('base')
    const b = values('candidate')
    assert.ok([...a, ...b].every(v => Number.isFinite(v) && v > 0), 'Invalid ' + key)
    summary[key] = { base: median(a), candidate: median(b), pairedRatio: median(b.map((v, i) => v / a[i])) }
  }
  // Tail budgets are host-specific. Keep them opt-in and in probe units.
  for (const [metric, limit] of Object.entries(budgets)) {
    assert.ok(['P95NS', 'P99NS', 'P999NS', 'RPS'].includes(metric), 'Unknown budget metric')
    assert.ok(Number.isFinite(limit) && limit > 0, 'Budget must be a positive number')
    const observed = summary[metric].candidate
    if (metric === 'RPS' ? observed < limit : observed > limit) failures.push({ metric, limit, observed })
  }
  return { failures, summary }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [, , base, candidate, ...args] = process.argv
  assert.ok(base && candidate, 'Supply base and candidate executables followed by probe flags')
  const budgets = JSON.parse(process.env.TAIL_BUDGETS ?? '{}')
  const pairs = []
  for (let i = 0; i < 4; i++) {
    const pair = {}
    for (const side of i % 2 ? ['candidate', 'base'] : ['base', 'candidate']) {
      const run = spawnSync(resolve(side === 'base' ? base : candidate), args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })
      if (run.error) throw run.error
      assert.ok(run.status === 0 || run.status === 1, 'Probe terminated unexpectedly')
      pair[side] = JSON.parse(run.stdout)
      assert.equal(run.status, pair[side].Completed === pair[side].Offered ? 0 : 1)
    }
    pairs.push(pair)
  }
  const report = summarize(pairs, budgets)
  console.log(JSON.stringify({ pairs, budgets, ...report }, null, 2))
  if (report.failures.length) process.exitCode = 1
}
