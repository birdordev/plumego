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
