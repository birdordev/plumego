import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'

const blockers = ['install', 'start', 'change', 'verify', 'handoff', 'upgrade', 'other']
const stages = ['healthy', 'delivery', 'handoff']
const keys = ['consent', 'team', 'hours', ...stages, 'help', 'blocker', 'day30'].sort()
const needs = ['diagnostics', 'governance', 'support']
const optional = ['deliveryHelp', 'need', 'paidPilot']
const rate = (n, d) => d ? n / d : null

function goal(size, confirmed, possible, required) {
  if (size !== 5) return null
  if (confirmed >= required) return true
  return confirmed + possible >= required ? null : false
}

export function summarize(rows) {
  assert.ok(Array.isArray(rows), 'Expected a JSON array')
  const teams = new Set()
  const demand = Object.fromEntries(needs.map(need => [need, { teams: 0, willing: 0 }]))
  const report = { teams: rows.length, healthy: 0, delivery: 0, independentDelivery: 0, pendingDelivery: 0, unknownDeliveryHelp: 0, handoff: 0, independent7: 0,
    pending7: 0, pending30: 0, missing30: 0, retained30: 0, help: 0, blockers: {} }
  for (const [index, row] of rows.entries()) {
    const error = 'Record ' + (index + 1) + ' violates consent or field constraints'
    assert.ok(row && typeof row === 'object' && keys.every(key => Object.hasOwn(row, key)) &&
      Object.keys(row).every(key => keys.includes(key) || optional.includes(key)), error)
    assert.ok(row.consent === true && typeof row.team === 'string' && /^[a-f0-9]{16}$/.test(row.team) && !teams.has(row.team), error)
    teams.add(row.team)
    assert.ok(Number.isFinite(row.hours) && row.hours >= 0 && Number.isSafeInteger(row.help) && row.help >= 0, error)
    assert.ok(row.blocker === null || blockers.includes(row.blocker), error)
    let previous = 0
    for (const stage of stages) {
      const value = row[stage]
      if (value === null) {
        previous = Infinity
        continue
      }
      assert.ok(Number.isFinite(value) && value >= previous && value <= row.hours, error)
      previous = value
      report[stage]++
    }
    if (Object.hasOwn(row, 'deliveryHelp')) {
      assert.ok(row.delivery !== null && Number.isSafeInteger(row.deliveryHelp) && row.deliveryHelp >= 0, error)
      // Help is frozen at handoff or day seven. Later deliveries can accumulate more calls.
      assert.ok(row.delivery <= 168 ? row.deliveryHelp <= row.help : row.deliveryHelp >= row.help, error)
    }
    if (row.delivery === null) {
      if (row.help === 0) report.pendingDelivery++
    } else if (row.deliveryHelp === 0 || (row.delivery <= 168 && row.help === 0)) {
      report.independentDelivery++
    } else if (!Object.hasOwn(row, 'deliveryHelp') && (row.delivery <= 168 || row.help === 0)) {
      report.unknownDeliveryHelp++
    }
    if (Object.hasOwn(row, 'need') || Object.hasOwn(row, 'paidPilot')) {
      assert.ok(needs.includes(row.need) && typeof row.paidPilot === 'boolean', error)
      demand[row.need].teams++
      if (row.paidPilot) demand[row.need].willing++
    }
    report.help += row.help
    if (row.blocker) report.blockers[row.blocker] = (report.blockers[row.blocker] ?? 0) + 1
    if (row.handoff !== null && row.handoff <= 168 && row.help === 0) report.independent7++
    else if (row.hours < 168 && row.help === 0) report.pending7++
    if (row.hours < 720) {
      assert.ok(row.day30 === null, error)
      report.pending30++
    } else if (row.day30 === null) report.missing30++
    else {
      assert.ok(typeof row.day30 === 'boolean', error)
      if (row.day30) {
        assert.ok(row.delivery !== null && row.delivery <= 720, error)
        report.retained30++
      }
    }
  }
  const observed30 = rows.length - report.pending30 - report.missing30
  const deliveryGoal = goal(rows.length, report.independentDelivery,
    report.pendingDelivery + report.unknownDeliveryHelp, 4)
  const retentionGoal = goal(rows.length, report.retained30, report.pending30 + report.missing30, 3)
  for (const entry of Object.values(demand)) entry.readyForReview = entry.teams >= 3 && entry.willing >= 2
  const topBlockers = blockers.filter(key => report.blockers[key])
    .sort((a, b) => report.blockers[b] - report.blockers[a]).slice(0, 3)
  return { ...report, deliveryGoal, retentionGoal, demand, topBlockers, independentRate: rate(report.independent7, rows.length),
    observed30, retentionRate: rate(report.retained30, observed30) }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    console.log(JSON.stringify(summarize(JSON.parse(readFileSync(process.argv[2], 'utf8'))), null, 2))
  } catch (err) {
    console.error(err instanceof assert.AssertionError ? err.message : 'Cannot read the feedback file or parse its JSON')
    process.exitCode = 1
  }
}
