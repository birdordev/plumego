import assert from 'node:assert/strict'
import { test } from 'node:test'
import { lanes } from './capacity-profile.mjs'
import { capacityCases, evaluate, recoveryTimes, zeroTolerance } from './release-gate.mjs'

function evidenceFixture() {
  const zero = Object.fromEntries([...zeroTolerance, 'unresolved_differences'].map((key) => [key, 0]))
  const policy = {
    deployment: 'staging', revision: 'candidate', canary_min_seconds: 900, features: [],
    degraded_topologies: { worker_loss: 'one short Worker removed', database_failover: 'replacement writer protected' },
    recovery_limits_seconds: Object.fromEntries([...recoveryTimes, 'restore_seconds'].map((key) => [key, 30])),
  }
  const limits = {
    phase: { min_completed_per_second: 0, max_backlog_growth: 500, max_drain_seconds: 20, min_archived_rows: 0 },
    lanes: Object.fromEntries(Object.keys(lanes).map((lane) => [lane, {
      max_api_p99_ms: 100, max_offer_p99_ms: 100, max_queue_p99_ms: 100,
      max_terminal_p99_ms: 100, max_oldest_runnable_ms: 100, max_rejected_fraction: 0,
    }])),
    timer: { max_dispatch_p99_ms: 100, max_queue_p99_ms: 100, max_terminal_p99_ms: 100, max_oldest_runnable_ms: 100 },
  }
  const profile = {
    io_delay_ms: 120, payload_bytes: 512, in_flight: 4, batch: 4, drain_seconds: 20,
    connections: { database_max: 20, reserved: 2, roles: { api: { replicas: 2, max_open: 8, auxiliary: 1 } } },
    phases: {},
  }
  const evidence = {}
  function record(name, report) {
    evidence[name] = { deployment: policy.deployment, revision: policy.revision, report: { mode: 'target', ...report } }
  }
  for (const [name, phase] of Object.entries(capacityCases)) {
    const timers = phase === 'control' ? 0 : 8
    const rates = Object.fromEntries(Object.keys(lanes).map((lane) => [lane, phase === 'control' && lane !== 'cold' ? 0 : 1]))
    const seconds = 8
    profile.phases[phase] = { seconds, rates, timers, jitter_ms: 0, topology: 'full deployment', limits }
    const row = {
      phase, topology: policy.degraded_topologies[name] ?? 'full deployment', failures: [],
      offered_rates: rates, offered_seconds: seconds, backlog_growth: 0, drain_seconds: 1, archived_rows: 0,
      database: { connection_budget: 18, max_connections: 20, reserved_connections: 2, peak_client_connections: 12 },
      workload: { io_delay_ms: 120, payload_bytes: 512, in_flight: 4, batch: 4, timers, jitter_ms: 0 },
      lanes: {},
    }
    const active = Object.keys(rates).filter((lane) => rates[lane])
    if (timers) active.push('timer')
    for (const lane of active) {
      const [group, topic] = lanes[lane] ?? ['hot', 'demo.record']
      row.lanes[lane] = {
        offered: 8, persisted: 8, acknowledged: 8, completed: 8, terminal_samples: 8,
        completed_during_offer: 8, responses: { accepted: 8 }, failed: 0, pending: 0,
        acknowledged_ids_missing: 0, rejected_fraction: 0, retried_runs: lane === 'retry' ? 8 : 0,
        api_p99_ms: 3, offer_p99_ms: 3, dispatch_p99_ms: 5, queue_p99_ms: 5, terminal_p99_ms: 9,
        oldest_runnable_ms: 9, tenant_group: group, task_type: topic,
      }
    }
    row.completed_per_second = active.length
    record(name, { passed: true, phases: [row] })
  }
  record('business', { ...zero, acknowledged_runs_checked: 8, effects_checked: 4, ledger_reviewed: true,
    submit_windows_exercised: true, result_windows_exercised: true, receiver_commit_disconnect_exercised: true })
  record('failover', {
    ...zero, ...Object.fromEntries(recoveryTimes.map((metric) => [metric, 2])),
    acknowledged_runs_checked: 8, second_cut_results_checked: 9, old_endpoint_rejected_write: true,
    old_worker_rejected_write: true, commit_horizon_verified: true, admission_paused_without_sync: true,
  })
  record('restore', { ...zero, claims_checked: 2, schedule_cursors_checked: 1, post_target_effects_detected: 1,
    sender_paused_during_reconciliation: true, original_keys_preserved: true, restore_seconds: 4 })
  record('rollback', { in_flight_runs_checked: 1, run_ids_preserved: true, task_versions_preserved: true,
    idempotency_preserved: true, compatible_workers_drained: true })
  record('canary', { ...zero, observed_seconds: 900, acknowledged_runs_checked: 8, effects_checked: 4,
    latency_slo_met: true, backlog_slo_met: true, reconciliation_cycle_completed: true })
  return { policy, profile, evidence }
}

function decide(fixture, stage = 'preflight') {
  return evaluate(fixture.policy, fixture.profile, fixture.evidence, stage)
}

test('accepts complete target evidence and retains throughput rounding at an exact half cent', () => {
  const fixture = evidenceFixture()
  assert.equal(decide(fixture).passed, true)
  assert.equal(decide(fixture, 'promote').passed, true)
  const row = fixture.evidence.control.report.phases[0]
  row.lanes.cold.completed_during_offer = 1
  row.completed_per_second = 0.12
  assert.equal(decide(fixture).passed, true)
})

test('rejects mismatched topologies and missing evidence', () => {
  const fixture = evidenceFixture()
  fixture.evidence.database_failover.report = fixture.evidence.worker_loss.report
  assert.deepEqual(decide(fixture).failures, [{ scope: 'database_failover', check: 'topology_mismatch' }])
  delete fixture.evidence.database_failover
  assert.deepEqual(decide(fixture).failures, [{ scope: 'database_failover', check: 'evidence_missing' }])
})

test('recomputes capacity checks from samples, limits and offered work', () => {
  const fixture = evidenceFixture()
  const row = fixture.evidence.soak.report.phases[0]
  row.lanes.cold.queue_p99_ms = NaN
  assert.ok(decide(fixture).failures.some(({ check }) => check === 'max_queue_p99_ms_cold'))
  row.lanes.cold.queue_p99_ms = 121_000
  assert.ok(decide(fixture).failures.some(({ check }) => check === 'queue_p99_ms'))
  row.lanes.cold.queue_p99_ms = 5
  row.lanes.cold.offered--
  row.completed_per_second *= 2
  assert.deepEqual(decide(fixture).failures, [
    { scope: 'soak', check: 'lane_accounting_cold' },
    { scope: 'soak', check: 'throughput_accounting' },
  ])
})

test('rejects local evidence and reports for a different revision', () => {
  const fixture = evidenceFixture()
  fixture.evidence.restore.revision = 'previous'
  fixture.evidence.sustained.report.mode = 'local'
  delete fixture.evidence.rollback.report.mode
  assert.deepEqual(decide(fixture).failures, [
    { scope: 'sustained', check: 'target_capacity_failed' },
    { scope: 'restore', check: 'deployment_or_revision_mismatch' },
    { scope: 'rollback', check: 'target_report_required' },
  ])
})

test('enforces failover limits, zero tolerance, feature evidence and canary duration', () => {
  const fixture = evidenceFixture()
  fixture.evidence.failover.report.fully_reconciled_seconds = 31
  fixture.evidence.business.report.duplicate_effects = 1
  fixture.evidence.canary.report.stale_writes_accepted = 1
  fixture.evidence.canary.report.observed_seconds = 899
  fixture.policy.features.push('multi_region')
  assert.deepEqual(decide(fixture, 'promote').failures, [
    { scope: 'business', check: 'duplicate_effects' },
    { scope: 'failover', check: 'fully_reconciled_seconds', observed: 31, limit: 30 },
    { scope: 'multi_region', check: 'evidence_missing' },
    { scope: 'canary', check: 'observation_window' },
    { scope: 'canary', check: 'stale_writes_accepted' },
  ])
})
