import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const count = n => Number.isSafeInteger(n) && n >= 0
const validModel = model => typeof model === 'string' && /^[A-Za-z0-9][A-Za-z0-9._:/-]{0,119}$/.test(model)
const fields = ['id', 'turn', 'model', 'input', 'cached', 'output', 'usdMicros']

// Input includes the cached subset. Output includes any billed reasoning tokens.
export function validateUsage(usage) {
  assert.ok(validModel(usage.model) && count(usage.turns) && usage.turns > 0, 'Invalid model or turn count')
  const { input, cached, output, usdMicros } = usage
  assert.ok([input, cached, output, input + output].every(count) && cached <= input, 'Invalid token counters')
  assert.ok(usdMicros === null || count(usdMicros), 'Invalid billed USD micros')
  return { tokens: input + output, cost: usdMicros === null ? null : usdMicros / 1e6 }
}

export function attachUsage(metrics, ledger) {
  const sessions = new Map(metrics.map(m => [m.id, new Map()]))
  assert.ok(sessions.size && sessions.size === metrics.length, 'Missing or duplicate session')
  let model
  for (const line of ledger.split(/\r?\n/).filter(Boolean)) {
    let event
    try { event = JSON.parse(line) } catch { throw new Error('Invalid usage JSON') }
    assert.ok(event && Object.keys(event).length === fields.length &&
      fields.every(key => Object.hasOwn(event, key)), 'Unexpected usage fields')
    const turns = sessions.get(event.id)
    assert.ok(turns && !turns.has(event.turn), 'Unknown session or duplicate turn')
    validateUsage({ ...event, turns: event.turn })
    model ??= event.model
    assert.ok(event.model === model, 'Mixed model revisions')
    turns.set(event.turn, event)
  }
  return metrics.map(m => {
    const turns = sessions.get(m.id)
    assert.ok(turns.size > 0 && turns.size === m.usageTurns, 'Incomplete usage ledger')
    const usage = { model, turns: turns.size, input: 0, cached: 0, output: 0, usdMicros: 0 }
    for (let i = 1; i <= turns.size; i++) {
      const event = turns.get(i)
      assert.ok(event, 'Missing turn')
      for (const key of ['input', 'cached', 'output', 'usdMicros']) {
        if (event[key] === null) usage[key] = null
        else if (usage[key] !== null) usage[key] += event[key]
      }
    }
    const totals = validateUsage(usage)
    for (const key of ['tokens', 'cost']) {
      assert.ok(m[key] === null || m[key] === totals[key], 'Conflicting usage total')
    }
    return { ...m, ...totals, usage }
  })
}

// Convert one host JSONL stream at a time. Never echo raw events or infer a bill.
export function extract(id, model, stream) {
  assert.ok(/^(pair|calibration|maintenance30|maintenance|pilot|full)-\d+-\d+-[AB]-[a-f0-9]{16}$/.test(id) &&
    validModel(model), 'Expected a scheduled id and pinned model')
  const events = []
  let thread = false
  let pending = false
  for (const line of stream.split(/\r?\n/).filter(Boolean)) {
    let event
    try { event = JSON.parse(line) } catch { throw new Error('Invalid host JSON') }
    assert.ok(typeof event?.type === 'string', 'Invalid host event')
    assert.ok(!['turn.failed', 'error'].includes(event.type), 'Reconcile failed turns with the provider ledger')
    if (event.type === 'thread.started') {
      assert.ok(!thread && !pending && !events.length, 'Expected one session')
      thread = true
    }
    if (event.type === 'turn.started') {
      assert.ok(!pending, 'Unfinished turn')
      pending = true
    }
    if (event.type !== 'turn.completed') continue
    pending = false
    const { input_tokens: input, cached_input_tokens: cached, output_tokens: output } = event.usage ?? {}
    const turn = events.length + 1
    validateUsage({ model, turns: turn, input, cached, output, usdMicros: null })
    events.push({ id, turn, model, input, cached, output, usdMicros: null })
  }
  assert.ok(!pending, 'Unfinished turn')
  assert.ok(events.length, 'No completed turn usage')
  return events
}

if (resolve(process.argv[1] ?? '') === fileURLToPath(import.meta.url)) {
  try {
    for (const event of extract(process.argv[2], process.argv[3], readFileSync(0, 'utf8'))) {
      console.log(JSON.stringify(event))
    }
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
