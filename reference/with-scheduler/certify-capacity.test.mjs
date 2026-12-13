import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { checkLimits, localProfile, validateProfile } from './capacity-profile.mjs'
import { offer, postgresEnvironment, summarizeReports } from './certify-capacity.mjs'
import { seconds } from './drill-runtime.mjs'

test('a saturated generator accounts for every offered batch without waiting for a free slot', async () => {
  const api = {
    async request(_tenant, _path, { runs }) {
      await delay(150)
      return [202, { data: { ids: runs.map(({ idempotency_key: key }) => key) } }]
    },
  }
  const { counts, offerP99, apiP99, ids } = await offer(api, 'cold', 20, 'cert-slow', seconds() + 0.01, 1, {
    ...localProfile(), batch: 1, in_flight: 1,
  })
  assert.equal(Object.values(counts).reduce((sum, count) => sum + count, 0), 20)
  assert.ok(counts.generator_overrun > 0)
  assert.equal(counts.accepted, ids.length)
  assert.ok(apiP99 > offerP99)
})

test('a missing measurement or accepted run fails certification', () => {
  const limits = localProfile().phases.sustained.limits
  const cold = {
    responses: { accepted: 8 }, acknowledged: 8, persisted: 8, completed: 8, terminal_samples: 8,
    api_p99_ms: 10, offer_p99_ms: 0, oldest_runnable_ms: 100, queue_p99_ms: 12,
    terminal_p99_ms: 22, rejected_fraction: 0, acknowledged_ids_missing: 0,
  }
  const report = { completed_per_second: 2, backlog_growth: 0, drain_seconds: 1, archived_rows: 0, lanes: { cold } }
  assert.deepEqual(checkLimits(report, limits), [])
  cold.queue_p99_ms = null
  cold.acknowledged_ids_missing = 1
  assert.deepEqual(checkLimits(report, limits).map(({ metric }) => metric), ['queue_p99_ms', 'accounting'])
})

test('rejects scenarios with omitted traffic and oversized request bodies', () => {
  const profile = localProfile()
  validateProfile(profile)
  const missing = structuredClone(profile)
  missing.phases.soak.rates.retry = 0
  assert.throws(() => validateProfile(missing), /soak\.rates\.retry/)
  assert.throws(() => validateProfile({ ...profile, batch: 128, payload_bytes: 64000 }), /request limit/)
})

test('keeps PostgreSQL credentials out of child arguments and forces read-only queries', () => {
  const env = postgresEnvironment('postgresql://reader:fixture%20secret@localhost:5432/tasks?sslmode=verify-full')
  assert.equal(env.PGDATABASE, 'tasks')
  assert.equal(env.PGPASSWORD, 'fixture secret')
  assert.equal(env.PGSSLMODE, 'verify-full')
  assert.match(env.PGOPTIONS, /default_transaction_read_only=on/)
  assert.equal(postgresEnvironment("host=localhost dbname=tasks user=reader password='embedded space'").PGPASSWORD, 'embedded space')
  assert.throws(() => postgresEnvironment("host=localhost dbname=tasks user=reader options='-c default_transaction_read_only=off'"),
    /^Error: invalid read-only PostgreSQL connection configuration$/)
  assert.throws(() => postgresEnvironment('host=localhost host=other dbname=tasks user=reader'),
    /^Error: invalid read-only PostgreSQL connection configuration$/)
})

test('summary requires all phases and never mixes local and target runs', () => {
  const passed = { phase: 'control', failures: [], lanes: { cold: { terminal_p99_ms: 44 } } }
  const summary = summarizeReports([{ mode: 'local', phases: [passed] }])
  assert.equal(summary.passed, false)
  assert.equal(summary.cold_control_terminal_p99_ms, 44)
  assert.deepEqual(summary.missing_passing_phases, ['sustained', 'burst', 'soak', 'degraded'])
  assert.throws(() => summarizeReports([{ mode: 'local', phases: [] }, { mode: 'target', phases: [] }]),
    /summarized independently/)
})
