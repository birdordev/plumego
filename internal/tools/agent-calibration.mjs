import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { schedule, score } from './agent-benchmark.mjs'

export function summarize(plan, calls) {
  const ids = new Set(plan.map(row => row.id))
  const grouped = new Map()
  for (const event of calls) {
    assert.ok(ids.has(event.id), 'Unexpected session')
    for (const key of ['start', 'end', 'bytes']) {
      assert.ok(Number.isSafeInteger(event[key]) && event[key] >= 0, 'Invalid ' + key)
    }
    assert.ok(event.end >= event.start, 'Invalid duration')
    assert.ok(event.status === null || Number.isInteger(event.status))
    assert.ok(['go test', 'make gates', 'plumego agents validate-diff', 'plumego', 'gofmt', 'other'].includes(event.kind))
    if (!grouped.has(event.id)) grouped.set(event.id, [])
    grouped.get(event.id).push(event)
  }
  return plan.map(({ id }) => {
    const events = grouped.get(id)?.sort((a, b) => a.start - b.start)
    assert.ok(events?.length, 'Missing trace for ' + id)
    const sum = (list, value) => list.reduce((n, event) => n + value(event), 0)
    const checks = events.filter(event => ['go test', 'make gates', 'plumego agents validate-diff'].includes(event.kind))
    const gates = checks.filter(event => event.kind === 'make gates')
    const seconds = (Math.max(...events.map(event => event.end)) - events[0].start) / 1000
    return { id, seconds, calls: events.length, bytes: sum(events, e => e.bytes),
      gates: gates.length, repeatGateMs: sum(gates.slice(1), e => e.end - e.start),
      checks: checks.length, extraChecks: Math.max(0, checks.length - 1),
      checkMs: sum(checks, e => e.end - e.start), failedChecks: checks.filter(e => e.status !== 0).length,
      overBudget: seconds > 180 || events.length > 10 }
  })
}

export function report(seed, calls, results) {
  const mode = results[0]?.id?.split('-')[0]
  assert.ok(['calibration', 'maintenance', 'maintenance30'].includes(mode))
  const plan = schedule(mode, seed)
  const rows = summarize(plan, calls)
  const stats = score(plan, results)
  const byID = new Map(results.map(result => [result.id, result]))
  const pairedKeys = ['seconds', 'bytes', 'calls']
  if (results.every(r => r.usage)) {
    pairedKeys.push('tokens', 'input', 'cached', 'output')
    if (results.every(r => r.cost !== null)) pairedKeys.push('usdMicros')
  }
  for (const row of rows) {
    const result = byID.get(row.id)
    if (result.usage) Object.assign(row, { tokens: result.tokens, ...result.usage })
    assert.equal(result.seconds, row.seconds, 'Trace duration mismatch for ' + row.id)
  }
  if (mode.startsWith('maintenance')) {
    const evidence = new Map(results.map(result => [result.id, result.evidence]))
    for (const row of rows) {
      const final = evidence.get(row.id)?.final
      assert.ok(final, 'Missing delivery evidence for ' + row.id)
      if (final.reason !== 'no-submission') {
        assert.equal(typeof final.delivery, 'boolean')
        assert.ok(Number.isSafeInteger(final.deliveryMs) && final.deliveryMs >= 0)
      }
      row.deliveryMs = final.deliveryMs ?? 0
      row.delivery = final.delivery ?? null
    }
  }
  const passed = new Set(results.filter(result => result.final).map(result => result.id))
  const groups = {}
  for (const group of ['A', 'B']) {
    const selected = rows.filter((_, i) => plan[i].group === group)
    const keys = ['seconds', 'calls', 'bytes', 'gates', 'repeatGateMs', 'checks', 'extraChecks', 'checkMs', 'failedChecks']
    const median = key => selected.map(row => row[key]).sort((a, b) => a - b)[Math.floor(selected.length / 2)]
    const totals = Object.fromEntries(keys.map(key => [key, selected.reduce((n, item) => n + item[key], 0)]))
    groups[group] = { ...stats[group], totals, median: Object.fromEntries(keys.map(key => [key, median(key)])),
      overBudget: selected.filter(row => row.overBudget).length,
      withinBudgetPassed: selected.filter(row => !row.overBudget && passed.has(row.id)).length }
    if (mode.startsWith('maintenance')) {
      assert.ok(selected.every(row => !passed.has(row.id) || row.delivery === true), 'Success without delivery gate')
      groups[group].delivery = {
        passed: selected.filter(row => row.delivery).length,
        missing: selected.filter(row => row.delivery === null).length,
        ms: selected.reduce((n, row) => n + row.deliveryMs, 0),
        extraGateSessions: selected.filter(row => row.gates > 0).length,
      }
    }
  }
  const pairs = Object.values(Object.groupBy(plan, row => row.taskNumber + '/' + row.repeat))
  const measurements = new Map(rows.map(row => [row.id, row]))
  const pairedDelta = {}
  for (const key of pairedKeys) {
    const deltas = pairs.map(pair => {
      const value = group => measurements.get(pair.find(row => row.group === group).id)[key]
      return value('B') - value('A')
    }).sort((a, b) => a - b)
    pairedDelta[key] = {
      median: Number(deltas[Math.floor(deltas.length / 2)].toFixed(3)),
      higherB: deltas.filter(d => d > 0).length,
      lowerB: deltas.filter(d => d < 0).length,
      equal: deltas.filter(d => d === 0).length,
    }
  }
  return { groups, paired: stats.paired, pairedDelta, targetMet: stats.targetMet, rows }
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) {
  const [, , seed, trace, results] = process.argv
  const calls = readFileSync(trace, 'utf8').trim().split('\n').map(line => JSON.parse(line))
  console.log(JSON.stringify(report(seed, calls, JSON.parse(readFileSync(results, 'utf8'))), null, 2))
}
