import assert from 'node:assert/strict'

const providers = ['mock', 'openai', 'claude'].flatMap(name =>
  ['start', 'complete', 'cancel', 'truncated'].map(scenario => 'TestAnswer/' + name + '/' + scenario))

export const contracts = {
  local: [...providers, 'TestDiscovery', 'TestWatchFailureAndClose', 'TestCompletion/kv', 'TestCompletion/sql',
    'TestStreamDrain/complete', 'TestStreamDrain/cancelled', 'TestLocalContracts'],
  database: ['TestDialect', 'TestTaskCompletion', 'TestGenerationFence/original',
    'TestGenerationFence/replacement', 'TestSQLContracts'],
}

// Go exits successfully if all selected tests skip. Count terminal events instead.
export function verifyContracts(output, required) {
  const passed = new Set()
  for (const line of output.trim().split('\n')) {
    const event = JSON.parse(line)
    assert.notEqual(event.Action, 'fail', event.Test ?? 'package failure')
    if (!required.includes(event.Test)) continue
    assert.notEqual(event.Action, 'skip', 'Skipped contract ' + event.Test)
    if (event.Action !== 'pass') continue
    assert.ok(!passed.has(event.Test), 'Repeated contract ' + event.Test)
    passed.add(event.Test)
  }
  for (const name of required) assert.ok(passed.has(name), 'Missing contract ' + name)
  return [...passed].sort()
}
