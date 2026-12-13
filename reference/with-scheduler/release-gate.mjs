import { deepStrictEqual } from 'node:assert'
import { readFileSync } from 'node:fs'
import { parseArgs } from 'node:util'
import { pathToFileURL } from 'node:url'
import { lanes, checkLimits, connectionBudget, fields, object, roundedRate, validateProfile } from './capacity-profile.mjs'

export const capacityCases = {
  control: 'control', sustained: 'sustained', burst: 'burst', soak: 'soak',
  worker_loss: 'degraded', database_failover: 'degraded',
}
export const recoveryTimes = [
  'writer_ready_seconds', 'synchronous_protection_restored_seconds', 'first_new_ack_seconds',
  'lease_recovered_seconds', 'backlog_drained_seconds', 'outbox_confirmed_seconds',
  'fully_reconciled_seconds', 'second_writer_ready_seconds',
]
export const zeroTolerance = ['acknowledged_runs_lost', 'duplicate_effects', 'stale_writes_accepted']
const features = {
  business_calendar: ['timezone', 'daylight_saving', 'exceptions', 'versioning', 'misfire'],
  multi_region: ['partition', 'single_writer', 'cross_region_deduplication', 'failback'],
  untrusted_execution: ['resource_limits', 'cancellation', 'cleanup', 'credential_isolation'],
}

const nonnegative = (value) => Number.isFinite(value) && value >= 0
const positive = (value) => nonnegative(value) && value > 0
const nonempty = (value) => typeof value === 'string' && value.trim().length > 0

function equal(actual, expected) {
  try {
    deepStrictEqual(actual, expected)
    return true
  } catch {
    return false
  }
}

function validatePolicy(policy, profile) {
  fields(policy, [
    'deployment', 'revision', 'degraded_topologies', 'recovery_limits_seconds', 'canary_min_seconds', 'features',
  ], 'release policy')
  validateProfile(profile)
  for (const key of ['deployment', 'revision']) {
    if (!nonempty(policy[key])) throw new Error('release policy requires ' + key)
  }
  fields(policy.degraded_topologies, ['worker_loss', 'database_failover'], 'degraded topologies')
  const names = Object.values(policy.degraded_topologies)
  if (!names.every(nonempty) || names[0] === names[1]) {
    throw new Error('provide distinct descriptions for the two degraded topologies')
  }
  fields(policy.recovery_limits_seconds, [...recoveryTimes, 'restore_seconds'], 'recovery limits')
  if (!Object.values(policy.recovery_limits_seconds).every(positive)) {
    throw new Error('each recovery limit requires a positive approved threshold')
  }
  if (!positive(policy.canary_min_seconds)) throw new Error('canary requires a positive minimum observation period')
  if (!Array.isArray(policy.features) || policy.features.some((feature) =>
    typeof feature !== 'string' || !Object.hasOwn(features, feature))) throw new Error('unknown release feature')
}

function capacity(require, failures, policy, profile, name, phase, data) {
  if (!require(data.mode === 'target' && data.passed === true, name, 'target_capacity_failed')) return
  const rows = data.phases
  if (!require(Array.isArray(rows) && rows.length === 1 && object(rows[0]) &&
    rows[0].phase === phase && equal(rows[0].failures, []), name, 'capacity_phase_missing_or_failed')) return

  const row = rows[0]
  const config = profile.phases[phase]
  const topology = policy.degraded_topologies[name] ?? config.topology
  require(row.topology === topology, name, 'topology_mismatch')
  require(equal(row.offered_rates, config.rates) && row.offered_seconds === config.seconds, name, 'offered_load_mismatch')
  require(equal(row.workload, {
    io_delay_ms: profile.io_delay_ms, payload_bytes: profile.payload_bytes, batch: profile.batch,
    in_flight: profile.in_flight, timers: config.timers, jitter_ms: config.jitter_ms,
  }), name, 'workload_mismatch')
  const expected = Object.keys(config.rates).filter((lane) => config.rates[lane])
  if (config.timers) expected.push('timer')
  const db = row.database
  if (!require(object(row.lanes) && equal(Object.keys(row.lanes).sort(), expected.sort()) &&
    object(db), name, 'incomplete_capacity_report')) return

  const budget = profile.connections
  require(db.connection_budget === connectionBudget(budget) && db.max_connections === budget.database_max &&
    db.reserved_connections === budget.reserved, name, 'connection_budget_mismatch')
  require(nonnegative(db.peak_client_connections), name, 'connection_peak_missing')
  for (const metric of Object.keys(config.limits.phase)) {
    const key = metric.slice(4)
    require(Number.isFinite(row[key]), name, key)
  }

  let completedInWindow = 0
  for (const [lane, measured] of Object.entries(row.lanes)) {
    if (!require(object(measured), name, 'invalid_lane_' + lane)) continue
    const bounds = lane === 'timer' ? config.limits.timer : config.limits.lanes[lane]
    const topic = lanes[lane] ?? ['hot', 'demo.record']
    const offered = lane === 'timer' ? config.timers : config.rates[lane] * config.seconds
    const responses = measured.responses
    require(object(responses) && Object.keys(responses).every((key) => key === 'accepted' || key === '429') &&
      Object.values(responses).every((n) => Number.isInteger(n) && n >= 0) &&
      Object.values(responses).reduce((sum, n) => sum + n, 0) === offered &&
      responses.accepted === measured.acknowledged && responses.accepted > 0 &&
      measured.offered === offered && equal([measured.tenant_group, measured.task_type], topic) &&
      measured.failed === 0 && measured.pending === 0 &&
      measured.rejected_fraction === (responses['429'] ?? 0) / offered &&
      (lane === 'timer' || measured.acknowledged_ids_missing === 0), name, 'lane_accounting_' + lane)

    const completed = measured.completed_during_offer
    const terminal = measured.completed
    if (require(Number.isInteger(completed) && Number.isInteger(terminal) && completed >= 0 && completed <= terminal,
      name, 'window_accounting_' + lane)) completedInWindow += completed
    for (const metric of Object.keys(bounds)) {
      require(nonnegative(measured[metric.slice(4)]), name, metric + '_' + lane)
    }
  }
  require(row.completed_per_second === roundedRate(completedInWindow / config.seconds), name, 'throughput_accounting')
  try {
    for (const issue of checkLimits(row, config.limits)) {
      failures.push({ scope: name, check: issue.metric, lane: issue.scope })
    }
  } catch {
    require(false, name, 'invalid_capacity_metrics')
  }
}

export function evaluate(policy, profile, evidence, stage) {
  validatePolicy(policy, profile)
  if (!object(evidence)) throw new Error('release evidence must be an object')
  if (stage !== 'preflight' && stage !== 'promote') throw new Error('invalid release stage')
  const failures = []

  function require(condition, scope, check) {
    if (!condition) failures.push({ scope, check })
    return condition
  }

  function report(name) {
    const item = evidence[name]
    if (!require(object(item), name, 'evidence_missing')) return null
    if (!require(item.deployment === policy.deployment && item.revision === policy.revision, name, 'deployment_or_revision_mismatch')) return null
    if (!require(object(item.report), name, 'report_missing')) return null
    if (!Object.hasOwn(capacityCases, name) && !require(item.report.mode === 'target', name, 'target_report_required')) return null
    return item.report
  }

  function metrics(data, name, keys, check) {
    for (const key of [...keys].sort()) require(check(data[key]), name, key)
  }
  function times(data, name, keys) {
    for (const key of [...keys].sort()) {
      const observed = data[key]
      const limit = policy.recovery_limits_seconds[key]
      if (!nonnegative(observed) || observed > limit) {
        failures.push({ scope: name, check: key, observed: nonnegative(observed) ? observed : null, limit })
      }
    }
  }
  const zero = (value) => value === 0
  const trueValue = (value) => value === true

  for (const [name, phase] of Object.entries(capacityCases)) {
    const data = report(name)
    if (data) capacity(require, failures, policy, profile, name, phase, data)
  }
  const business = report('business')
  if (business) {
    metrics(business, 'business', ['acknowledged_runs_checked', 'effects_checked'], positive)
    metrics(business, 'business', [...zeroTolerance, 'unresolved_differences'], zero)
    metrics(business, 'business', ['ledger_reviewed', 'submit_windows_exercised', 'result_windows_exercised',
      'receiver_commit_disconnect_exercised'], trueValue)
  }
  const failover = report('failover')
  if (failover) {
    metrics(failover, 'failover', ['acknowledged_runs_checked', 'second_cut_results_checked'], positive)
    metrics(failover, 'failover', zeroTolerance, zero)
    metrics(failover, 'failover', ['old_endpoint_rejected_write', 'old_worker_rejected_write',
      'commit_horizon_verified', 'admission_paused_without_sync'], trueValue)
    times(failover, 'failover', recoveryTimes)
  }
  const restore = report('restore')
  if (restore) {
    metrics(restore, 'restore', ['claims_checked', 'schedule_cursors_checked', 'post_target_effects_detected'], positive)
    metrics(restore, 'restore', ['duplicate_effects', 'unresolved_differences'], zero)
    metrics(restore, 'restore', ['sender_paused_during_reconciliation', 'original_keys_preserved'], trueValue)
    times(restore, 'restore', ['restore_seconds'])
  }
  const rollback = report('rollback')
  if (rollback) {
    metrics(rollback, 'rollback', ['in_flight_runs_checked'], positive)
    metrics(rollback, 'rollback', ['run_ids_preserved', 'task_versions_preserved', 'idempotency_preserved',
      'compatible_workers_drained'], trueValue)
  }
  for (const feature of policy.features) {
    const data = report(feature)
    if (data) metrics(data, feature, features[feature], trueValue)
  }
  if (stage === 'promote') {
    const canary = report('canary')
    if (canary) {
      require(nonnegative(canary.observed_seconds) && canary.observed_seconds >= policy.canary_min_seconds,
        'canary', 'observation_window')
      metrics(canary, 'canary', ['acknowledged_runs_checked', 'effects_checked'], positive)
      metrics(canary, 'canary', [...zeroTolerance, 'unresolved_differences'], zero)
      metrics(canary, 'canary', ['latency_slo_met', 'backlog_slo_met', 'reconciliation_cycle_completed'], trueValue)
    }
  }
  return { passed: failures.length === 0, stage, failures }
}

function main() {
  const { values } = parseArgs({
    options: { policy: { type: 'string' }, 'capacity-profile': { type: 'string' },
      evidence: { type: 'string' }, stage: { type: 'string' }, help: { type: 'boolean', short: 'h' } },
  })
  if (values.help) {
    console.log('Usage: node release-gate.mjs --policy <file> --capacity-profile <file> --evidence <file> --stage preflight|promote')
    return
  }
  const stage = values.stage
  let decision
  try {
    const files = [values.policy, values['capacity-profile'], values.evidence]
    if (!files.every(nonempty)) throw new Error('policy, capacity profile and evidence files are required')
    const [policy, profile, evidence] = files.map((path) => JSON.parse(readFileSync(path, 'utf8')))
    decision = evaluate(policy, profile, evidence, stage)
  } catch (error) {
    decision = { passed: false, stage, error: error instanceof SyntaxError ? 'invalid release evidence JSON' : error.message }
  }
  console.log(JSON.stringify(decision, null, 2))
  if (!decision.passed) process.exitCode = 1
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    main()
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
