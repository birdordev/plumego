import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'

const blockers = ['install', 'start', 'change', 'verify', 'handoff', 'upgrade', 'other']
const stages = ['healthy', 'delivery', 'handoff']
const keys = ['consent', 'team', 'hours', ...stages, 'help', 'blocker', 'day30'].sort()
const rate = (n, d) => d ? n / d : null

export function summarize(rows) {
  assert.ok(Array.isArray(rows), 'Expected a JSON array')
  const teams = new Set()
  const report = { teams: rows.length, healthy: 0, delivery: 0, handoff: 0, independent7: 0,
    pending7: 0, pending30: 0, missing30: 0, retained30: 0, help: 0, blockers: {} }
  for (const [index, row] of rows.entries()) {
    const error = 'Record ' + (index + 1) + ' violates consent or field constraints'
    assert.ok(row && typeof row === 'object' && Object.keys(row).sort().join('|') === keys.join('|'), error)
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
      if (row.day30) report.retained30++
    }
  }
  const observed30 = rows.length - report.pending30 - report.missing30
  return { ...report, independentRate: rate(report.independent7, rows.length),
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
