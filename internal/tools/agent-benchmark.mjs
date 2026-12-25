import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { pathToFileURL } from 'node:url'
import { validateUsage } from './agent-usage.mjs'

const tasks = [
  'Add order lookup for valid, invalid, and missing IDs',
  'Prevent cross-organization reads and test revoked membership',
  'Allow cancellation except for completed orders',
  'Prevent duplicate audit entries on concurrent cancellations',
  'Move cancellation into the domain layer and preserve lookup responses',
  'Paginate orders in a stable order',
  'Add a read-only admin page scoped to the organization',
  'Deduplicate order creation by key and reject conflicting inputs',
  'Add audit timestamps while preserving existing records',
  'Roll back audit entries when order writes fail',
  'Stop blocked storage reads on request cancellation',
  'Prevent read-only roles from writing orders',
  'Export visible orders as CSV',
  'Verify that shutdown waits for in-flight requests',
  'Replace static credentials with revocable sessions and preserve tenant isolation',
  'Add a transactional outbox and retry after restart',
  'Persist receipts to prevent duplicate delivery effects',
  'Enforce a request budget for summaries',
  'Stop upstream generation on stream disconnect',
  'Extend lookup and cancellation responses while preserving older clients',
  'Reserve an order across independent SQLite processes',
  'Migrate audit history before a follow-up change',
]

export function schedule(mode, seed) {
  assert.ok(['pair', 'calibration', 'pilot', 'full', 'maintenance', 'maintenance30'].includes(mode) && seed, 'expected pair|calibration|pilot|full|maintenance|maintenance30 and a seed')
  const trial = createHash('sha256').update(seed).digest('hex').slice(0, 16)
  const rows = []
  const count = mode === 'full' ? 20 : 5
  const numbers = mode.startsWith('maintenance') ? [9, 16, 20, 21, 22]
    : mode === 'pair' ? [2] : Array.from({ length: count }, (_, i) => i + 1)
  const repeats = mode === 'pair' || mode === 'maintenance' ? 1 : mode === 'full' ? 5 : 3
  for (const taskNumber of numbers) {
    for (let repeat = 1; repeat <= repeats; repeat++) {
      for (const group of ['A', 'B']) {
        const id = [mode, taskNumber, repeat, group, trial].join('-')
        rows.push({ id, group, taskNumber, task: tasks[taskNumber - 1], repeat })
      }
    }
  }
  const order = row => createHash('sha256').update(seed + ':' + row.id).digest('hex')
  return rows.sort((a, b) => order(a).localeCompare(order(b)))
}

function stats(runs) {
  const successes = runs.filter(r => r.final).length
  const failedFirst = runs.filter(r => !r.first)
  const recovered = failedFirst.filter(r => r.final && r.interventions === 0).length
  const sum = key => runs.reduce((n, r) => n + r[key], 0)
  const total = key => runs.some(r => r[key] === null) ? null : sum(key)
  const perSuccess = key => successes && total(key) !== null ? total(key) / successes : null
  const times = runs.map(r => r.seconds).sort((a, b) => a - b)
  const percentile = p => times[Math.ceil(p * times.length) - 1]
  // Wilson intervals describe individual proportions and do not test differences between groups.
  function interval(rate) {
    const n = runs.length
    const z = 1.96
    const center = rate + z ** 2 / (2 * n)
    const radius = z * Math.sqrt((rate * (1 - rate) + z ** 2 / (4 * n)) / n)
    return [center - radius, center + radius].map(v => Math.min(1, Math.max(0, v / (1 + z ** 2 / n))))
  }
  return {
    first95: interval(sum('first') / runs.length), final95: interval(successes / runs.length),
    runs: runs.length, first: sum('first') / runs.length, final: successes / runs.length,
    autonomousRecoveryRate: failedFirst.length ? recovered / failedFirst.length : null,
    regressions: runs.filter(r => r.first && !r.final).length,
    ...(runs.every(r => r.usage) ? {
      model: runs[0].usage.model,
      usage: Object.fromEntries(['turns', 'input', 'cached', 'output', 'usdMicros'].map(key =>
        [key, runs.some(r => r.usage[key] === null) ? null : runs.reduce((n, r) => n + r.usage[key], 0)])),
    } : {}),
    tokensPerSuccess: perSuccess('tokens'),
    costPerSuccess: perSuccess('cost'),
    secondsP50: percentile(0.5), secondsP95: percentile(0.95),
    tokens: total('tokens'), interventions: sum('interventions'),
    unrelatedFiles: sum('unrelatedFiles'), critical: sum('critical'),
  }
}

function pairedOutcomes(rows) {
  const pairs = Object.groupBy(rows, row => row.taskNumber + '/' + row.repeat)
  const outcome = key => {
    const counts = { both: 0, onlyA: 0, onlyB: 0, neither: 0 }
    for (const pair of Object.values(pairs)) {
      const a = pair.find(r => r.group === 'A')
      const b = pair.find(r => r.group === 'B')
      assert.ok(pair.length === 2 && a && b, 'Expected one A and B per task and repeat')
      if (a[key]) counts[b[key] ? 'both' : 'onlyA']++
      else counts[b[key] ? 'onlyB' : 'neither']++
    }
    return counts
  }
  return { first: outcome('first'), final: outcome('final') }
}

export function score(plan, results) {
  const pair = plan.length === 2 && plan.every(row => row.id.startsWith('pair-'))
  const unmetered = pair || plan.every(row => /^maintenance(30)?-/.test(row.id)) || (plan.length === 30 && plan.every(row => row.id.startsWith('calibration-')))
  const byID = new Map(results.map(row => [row.id, row]))
  assert.equal(results.length, plan.length, 'include failed runs')
  assert.equal(byID.size, plan.length, 'duplicate run')
  let model
  const runs = plan.map(entry => {
    const result = byID.get(entry.id)
    assert.ok(result, 'missing ' + entry.id)
    for (const key of ['first', 'final', 'critical']) assert.equal(typeof result[key], 'boolean', entry.id + ' ' + key)
    for (const key of ['seconds', 'tokens', 'cost', 'interventions', 'unrelatedFiles']) {
      if (unmetered && ['tokens', 'cost'].includes(key) && result[key] === null) continue
      assert.ok(Number.isFinite(result[key]) && result[key] >= 0, entry.id + ' ' + key)
    }
    for (const key of ['tokens', 'interventions', 'unrelatedFiles']) {
      if (unmetered && key === 'tokens' && result[key] === null) continue
      assert.ok(Number.isSafeInteger(result[key]), entry.id + ' ' + key)
    }
    if (result.usage !== undefined) {
      const totals = validateUsage(result.usage)
      model ??= result.usage.model
      assert.ok(result.usage.model === model, 'Mixed model revisions')
      assert.ok(totals.tokens === result.tokens && totals.cost === result.cost, 'Inconsistent usage totals')
    }
    assert.ok(!result.critical || !result.final)
    return { ...result, ...entry }
  })
  const compare = rows => Object.fromEntries(['A', 'B'].map(group => [group, stats(rows.filter(r => r.group === group))]))
  const { A, B } = compare(runs)
  // Historical exports without provenance remain descriptive only.
  const formal = plan.length === 200 && runs.every(row => row.id.startsWith('full-') && row.simulate === false && row.usage && row.tokens > 0)
  const gain = B.first - A.first >= 0.1 - Number.EPSILON
  // Compare the exact billed amounts before rounding to dollars per success.
  const successes = group => BigInt(runs.filter(r => r.group === group && r.final).length)
  const bill = group => runs.filter(r => r.group === group).reduce((n, r) => n + BigInt(r.usage.usdMicros), 0n)
  const saving = formal && successes('A') > 0n && successes('B') > 0n && bill('A') > 0n &&
    5n * bill('B') * successes('A') <= 4n * bill('A') * successes('B')
  return {
    A, B, paired: pairedOutcomes(runs), targetMet: !formal ? null : !B.critical && (gain || (B.final >= A.final && saving)),
    byTask: Object.entries(Object.groupBy(runs, r => r.task)).map(([task, rows]) => ({ task, ...compare(rows), paired: pairedOutcomes(rows) })),
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [, , mode, seed, file] = process.argv
  const plan = schedule(mode, seed)
  const output = file ? score(plan, JSON.parse(readFileSync(file, 'utf8'))) : plan
  console.log(JSON.stringify(output, null, 2))
}
