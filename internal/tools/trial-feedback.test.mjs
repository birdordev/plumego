import assert from 'node:assert/strict'
import { test } from 'node:test'
import { summarize } from './trial-feedback.mjs'

const sample = { consent: true, team: 'd30f4aa3a3ea17ab', hours: 720,
  healthy: 0.25, delivery: 2, handoff: 168, help: 0, blocker: null, day30: true }

test('Count independent deliveries within seven days, pending follow-ups, missing responses, and confirmed churn', () => {
  const report = summarize([sample,
    { ...sample, team: '1111111111111111', day30: null, handoff: 169 },
    { ...sample, team: '2222222222222222', hours: 5.5, handoff: null, day30: null },
    { ...sample, team: '3333333333333333', day30: false, help: 1, blocker: 'start' }])
  assert.equal(report.independentRate, 0.25)
  assert.equal(report.pending7, 1)
  assert.equal(report.pending30, 1)
  assert.equal(report.missing30, 1)
  assert.equal(report.retentionRate, 0.5)
  assert.equal(report.blockers.start, 1)
  assert.ok(!JSON.stringify(report).includes(sample.team))
  assert.equal(summarize([]).retentionRate, null)
})

test('Reject missing consent, duplicates, extra fields, and inconsistent times without echoing input', () => {
  assert.throws(() => summarize([sample, sample]))
  for (const fields of [{ consent: false }, { token: 'private' }, { team: 'private' },
    { hours: 719 }, { healthy: null }, { handoff: 1 }, { blocker: 'private' }]) {
    assert.throws(() => summarize([{ ...sample, ...fields }]), e => !e.message.includes('private'))
  }
})

const cohort = () => Array.from({ length: 5 }, (_, i) => ({ ...sample, team: String(i).repeat(16) }))

test('First delivery is independent of later handoff assistance and unresolved follow-ups', () => {
  const rows = cohort()
  Object.assign(rows[0], { help: 1, deliveryHelp: 0 })
  Object.assign(rows[1], { help: 1, deliveryHelp: 1, day30: false })
  Object.assign(rows[2], { day30: null })
  Object.assign(rows[3], { hours: 180, day30: null })
  assert.equal(summarize(rows).independent7, 3)
  assert.equal(summarize(rows).deliveryGoal, true)
  assert.equal(summarize(rows).retentionGoal, null)
  delete rows[0].deliveryHelp
  assert.equal(summarize(rows).deliveryGoal, null)
  rows[0].deliveryHelp = 1
  rows[2].day30 = false
  rows[3].hours = 720
  rows[3].day30 = false
  assert.equal(summarize(rows).deliveryGoal, false)
  assert.equal(summarize(rows).retentionGoal, false)
  assert.equal(summarize(cohort()).retentionGoal, true)
  assert.equal(summarize(rows.slice(1)).deliveryGoal, null)
  assert.equal(summarize([...rows, sample]).retentionGoal, null)
})

test('Demand requires willingness for the same need and reports no team identifiers', () => {
  const rows = cohort()
  rows.forEach((row, i) => Object.assign(row, {
    need: i < 3 ? 'governance' : 'support', paidPilot: i >= 2,
    blocker: ['verify', 'start', 'start', 'change', 'other'][i],
  }))
  const report = summarize(rows)
  assert.deepEqual(report.topBlockers, ['start', 'change', 'verify'])
  assert.ok(!report.demand.support.readyForReview && !report.demand.governance.readyForReview)
  rows[0].paidPilot = true
  assert.equal(summarize(rows).demand.governance.readyForReview, true)
  for (const row of rows) assert.ok(!JSON.stringify(report).includes(row.team))
  for (const fields of [{ need: 'private' }, { paidPilot: true }, { deliveryHelp: 1 },
    { delivery: null, handoff: null }, { delivery: 180, handoff: null, help: 2, deliveryHelp: 1 },
    { need: 'support', paidPilot: 'private' }, { 'delivery|help': 1 }]) {
    assert.throws(() => summarize([{ ...sample, ...fields }]), e => !e.message.includes('private'))
  }
})
