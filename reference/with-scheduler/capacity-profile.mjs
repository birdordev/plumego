export const lanes = {
  hot: ['hot', 'demo.record'],
  cold: ['cold', 'demo.record'],
  cpu: ['hot', 'demo.compute'],
  io: ['hot', 'demo.io'],
  retry: ['hot', 'demo.record'],
}

export const phaseNames = ['control', 'sustained', 'burst', 'soak', 'degraded']
const phaseLimits = ['min_completed_per_second', 'max_backlog_growth', 'max_drain_seconds', 'min_archived_rows']
const laneLimits = ['max_api_p99_ms', 'max_offer_p99_ms', 'max_queue_p99_ms', 'max_terminal_p99_ms',
  'max_oldest_runnable_ms', 'max_rejected_fraction']
const timerLimits = ['max_dispatch_p99_ms', 'max_queue_p99_ms', 'max_terminal_p99_ms', 'max_oldest_runnable_ms']

export function localProfile() {
  const laneNames = Object.keys(lanes)
  const warm = { hot: 24, cold: 12, cpu: 12, io: 8, retry: 4 }
  const limits = {
    phase: { min_completed_per_second: 1, max_backlog_growth: 300, max_drain_seconds: 20, min_archived_rows: 0 },
    lanes: Object.fromEntries(laneNames.map((lane) => [lane, Object.fromEntries(
      laneLimits.map((key) => [key, key === 'max_rejected_fraction' ? 0 : 15000]),
    )])),
    timer: Object.fromEntries(timerLimits.map((key) => [key, 15000])),
  }
  Object.assign(limits.lanes.cold, { max_queue_p99_ms: 500, max_terminal_p99_ms: 750, max_oldest_runnable_ms: 750 })
  const roles = { api: [2, 16, 0], scheduler: [2, 16, 0], short: [2, 16, 1], io: [2, 8, 1],
    cpu: [1, 8, 1], finalizer: [1, 16, 0], archive: [1, 16, 0] }
  const config = [
    ['control', 2, { hot: 0, cold: 12, cpu: 0, io: 0, retry: 0 }, 0, 0, 'cold tenant only'],
    ['sustained', 4, warm, 12, 0, 'all pools'],
    ['burst', 2, Object.fromEntries(Object.entries(warm).map(([lane, rate]) => [lane, rate * 3])), 32, 0, 'all pools'],
    ['soak', 12, warm, 36, 1000, 'all pools and jitter'],
    ['degraded', 4, warm, 12, 0, 'one short Worker removed'],
  ]
  const phases = Object.fromEntries(config.map(([phase, seconds, rates, timers, jitter, topology]) =>
    [phase, { seconds, rates: { ...rates }, timers, jitter_ms: jitter, topology: 'local, ' + topology, limits: structuredClone(limits) }]))
  phases.soak.limits.phase.min_archived_rows = 512
  return {
    io_delay_ms: 120, payload_bytes: 512, in_flight: 4, batch: 4, drain_seconds: 20,
    connections: { database_max: 200, reserved: 24, roles: Object.fromEntries(Object.entries(roles).map(
      ([role, [replicas, max_open, auxiliary]]) => [role, { replicas, max_open, auxiliary }],
    )) },
    phases,
  }
}

export const object = (value) => value !== null && typeof value === 'object' && !Array.isArray(value)

export function roundedRate(rate) {
  const lower = Math.floor(rate * 100)
  if ((rate * 8) % 2 === 1 && lower % 2 === 0) return lower / 100
  return Number(rate.toFixed(2))
}

export function fields(value, expected, label) {
  if (!object(value) || Object.keys(value).length !== expected.length ||
      !expected.every((key) => Object.hasOwn(value, key))) {
    throw new Error(label + ' must contain ' + [...expected].sort().join(', '))
  }
}

function whole(value, min, max, label) {
  if (!Number.isInteger(value) || value < min || value > max) {
    throw new Error(label + ' must be an integer from ' + min + ' to ' + max)
  }
}

function validateLimits(limits, expected, label) {
  fields(limits, expected, label)
  for (const [key, value] of Object.entries(limits)) {
    if (!Number.isFinite(value) || value < 0) throw new Error('invalid threshold ' + label + '.' + key)
    if (key === 'max_rejected_fraction' && value > 1) throw new Error(label + '.' + key + ' exceeds 1')
  }
}

export function connectionBudget(budget) {
  fields(budget, ['database_max', 'reserved', 'roles'], 'connections')
  whole(budget.database_max, 1, 262143, 'connections.database_max')
  whole(budget.reserved, 1, budget.database_max, 'connections.reserved')
  if (!object(budget.roles) || !Object.keys(budget.roles).length) {
    throw new Error('connections.roles must declare every deployed role')
  }
  let planned = 0
  for (const [role, settings] of Object.entries(budget.roles)) {
    fields(settings, ['replicas', 'max_open', 'auxiliary'], role)
    whole(settings.replicas, 0, 10000, role + '.replicas')
    whole(settings.max_open, 0, 262143, role + '.max_open')
    whole(settings.auxiliary, 0, 262143, role + '.auxiliary')
    planned += settings.replicas * (settings.max_open + settings.auxiliary)
  }
  if (planned + budget.reserved > budget.database_max) {
    throw new Error('maximum replicas and reserved sessions exceed the database connection budget')
  }
  return planned
}

export function validateProfile(profile) {
  fields(profile, ['phases', 'connections', 'io_delay_ms', 'payload_bytes', 'drain_seconds', 'in_flight', 'batch'], 'profile')
  fields(profile.phases, phaseNames, 'phases')
  whole(profile.io_delay_ms, 1, 30000, 'io_delay_ms')
  whole(profile.payload_bytes, 0, 64000, 'payload_bytes')
  whole(profile.drain_seconds, 2, 3600, 'drain_seconds')
  whole(profile.in_flight, 1, 64, 'in_flight')
  whole(profile.batch, 1, 128, 'batch')
  if (profile.batch * (profile.payload_bytes + 256) >= 128 * 1024) {
    throw new Error('configured batch may exceed the API request limit')
  }
  connectionBudget(profile.connections)
  for (const [phase, config] of Object.entries(profile.phases)) {
    fields(config, ['seconds', 'rates', 'timers', 'jitter_ms', 'topology', 'limits'], phase)
    const { limits } = config
    fields(limits, ['phase', 'lanes', 'timer'], phase + '.limits')
    validateLimits(limits.phase, phaseLimits, phase + '.limits.phase')
    fields(limits.lanes, Object.keys(lanes), phase + '.limits.lanes')
    for (const [lane, values] of Object.entries(limits.lanes)) {
      validateLimits(values, laneLimits, phase + '.limits.lanes.' + lane)
    }
    validateLimits(limits.timer, timerLimits, phase + '.limits.timer')
    whole(config.seconds, 1, 86400, phase + '.seconds')
    whole(config.timers, phase === 'control' ? 0 : 1, phase === 'control' ? 0 : 10000, phase + '.timers')
    whole(config.jitter_ms, 0, 60000, phase + '.jitter_ms')
    if (config.jitter_ms >= 1000 * config.seconds) throw new Error(phase + '.jitter_ms must fit within the offered load window')
    if (typeof config.topology !== 'string' || !config.topology.trim()) throw new Error(phase + '.topology is required')
    fields(config.rates, Object.keys(lanes), phase + '.rates')
    for (const [lane, rate] of Object.entries(config.rates)) {
      const inactive = phase === 'control' && lane !== 'cold'
      whole(rate, inactive ? 0 : 1, inactive ? 0 : 100000, phase + '.rates.' + lane)
    }
    if (Object.values(config.rates).reduce((sum, n) => sum + n, 0) * config.seconds > 5_000_000) {
      throw new Error(phase + ' exceeds the measured cohort size limit')
    }
  }
}

export function checkLimits(report, limits) {
  const failures = []
  function check(scope, row, bounds) {
    for (const threshold of Object.keys(bounds).sort()) {
      const [direction, metric] = [threshold.slice(0, 3), threshold.slice(4)]
      const value = row[metric]
      const limit = bounds[threshold]
      if (!Number.isFinite(value) || (direction === 'max' ? value > limit : value < limit)) {
        failures.push({ scope, metric, value: value ?? null, threshold, limit })
      }
    }
  }
  check('phase', report, limits.phase)
  const db = report.database
  if (db && db.peak_client_connections > db.max_connections - db.reserved_connections) {
    failures.push({ scope: 'database', metric: 'connection_reserve', value: db.peak_client_connections })
  }
  for (const [lane, row] of Object.entries(report.lanes)) {
    check(lane, row, lane === 'timer' ? limits.timer : limits.lanes[lane])
    if (row.persisted !== row.acknowledged || row.completed !== row.acknowledged ||
        row.terminal_samples !== row.completed || row.acknowledged_ids_missing ||
        !object(row.responses) || Object.keys(row.responses).some((key) => key !== 'accepted' && key !== '429')) {
      failures.push({ scope: lane, metric: 'accounting', value: row })
    }
    if (lane === 'retry' && row.retried_runs !== row.acknowledged) {
      failures.push({ scope: lane, metric: 'retried_runs', value: row.retried_runs ?? null, expected: row.acknowledged })
    }
  }
  return failures
}
