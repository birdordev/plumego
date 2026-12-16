import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { createServer } from 'vite'

const cacheDir = await mkdtemp(join(tmpdir(), 'plumego-project-history-rollback-test.'))
let successfulRelease, releaseDifferences
let historyRollback, matchesRollback, matchesRollbackPlan
try {
  const server = await createServer({ appType: 'custom', cacheDir, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    ;({ successfulRelease, releaseDifferences } =
      await server.ssrLoadModule('/src/features/local-runtime/projects/release-comparison.ts'))
    ;({ historyRollback, matchesRollback, matchesRollbackPlan } =
      await server.ssrLoadModule('/src/features/local-runtime/projects/history-rollback.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cacheDir, { recursive: true, force: true })
}

const digest = (char) => char.repeat(64)
const target = { name: 'billing', version: 'v1', action: 'deploy', generation: digest('a'), runtime: 'go',
  host_sha256: digest('b'), artifact_sha256: digest('c'), fragment_sha256: digest('d'),
  memory_mib: 64, cpu_milli: 300, readiness_probe: true }
const manifest = { target, previous_state: 'absent', intent_sha256: digest('e') }
const plan = { kind: 'site-project-release', target: target.name, action: target.action, version: target.version,
  sha256: digest('f'), manifest: JSON.stringify(manifest), artifact_sha256: target.artifact_sha256 }
const receipt = { sha256: plan.sha256, status: 'succeeded', state: 'running' }
const entry = { id: crypto.randomUUID(), status: 'succeeded', plan, receipt }
const current = { version: 'v2', fragment_sha256: digest('1'), runtime: 'go' }
const observation = { name: 'billing', current_version: 'v2', versions: [target, current], state: 'running' }
const rollback = { ...target, action: 'rollback' }
const candidate = { ...manifest, target: rollback, previous_state: 'active', previous_fragment_sha256: current.fragment_sha256 }
const preview = { ...plan, action: 'rollback', manifest: JSON.stringify(candidate) }

test('rollback is bound to the successful version, host, artifact and observed baseline', () => {
  const ref = historyRollback(entry, 'billing', observation)
  assert.equal(ref.operation, entry.id)
  assert.ok(matchesRollbackPlan(ref, preview))
  assert.ok(historyRollback({ ...entry, plan: preview }, 'billing', observation))
  for (const change of [{ action: 'deploy' }, { runtime: 'java' }, { name: 'other' }, { version: 'v3' },
    { host_sha256: digest('8') }, { artifact_sha256: digest('8') }, { fragment_sha256: digest('8') }]) {
    const changed = { ...rollback, ...change }
    assert.equal(matchesRollback(ref, changed), false)
    assert.equal(matchesRollbackPlan(ref, { ...preview, manifest: JSON.stringify({ ...candidate, target: changed }) }), false)
  }
  assert.equal(matchesRollbackPlan(ref, { ...preview, manifest: JSON.stringify({ ...candidate, previous_fragment_sha256: digest('7') }) }), false)
})

test('rejects missing evidence, drift, retired projects and the current version', () => {
  for (const change of [{ receipt: undefined }, { status: 'failed' }, { receipt: { ...receipt, status: 'failed' } },
    { receipt: { ...receipt, state: 'rolled_back' } }, { receipt: { ...receipt, sha256: digest('0') } },
    { plan: { ...plan, manifest: '{}' } }, { plan: { ...plan, action: 'start' } }]) {
    assert.equal(historyRollback({ ...entry, ...change }, 'billing', observation), undefined)
  }
  for (const change of [{ state: 'retired' }, { current_version: 'v1' }, { name: 'other' },
    { versions: [current] }, { versions: [target] }, { versions: [current, { ...target, fragment_sha256: digest('2') }] }]) {
    assert.equal(historyRollback(entry, 'billing', { ...observation, ...change }), undefined)
  }
})

test('uses the effective artifact and unit after deployment limit edits', () => {
  const limits = { memory_mib: 128, cpu_milli: 500 }
  const edit = { limits, artifact_sha256: digest('6'), fragment_sha256: digest('7') }
  const modified = { ...manifest, target: { ...target, editable_limits: limits }, limit_edit: edit }
  const record = { ...entry, plan: { ...plan, artifact_sha256: edit.artifact_sha256, manifest: JSON.stringify(modified) } }
  assert.equal(historyRollback(record, 'billing', observation), undefined)
  const ref = historyRollback(record, 'billing', { ...observation, versions: [current, { ...target, ...edit }] })
  assert.equal(matchesRollback(ref, rollback), false)
  assert.equal(matchesRollback(ref, { ...rollback, ...edit }), true)
})

test('compare only successful same-project releases using effective limits and evidence', () => {
  const base = successfulRelease(entry, 'billing')
  assert.equal(releaseDifferences(base, base), undefined)
  assert.equal(successfulRelease(entry, 'other'), undefined)
  assert.equal(successfulRelease({ ...entry, receipt: { ...receipt, state: 'rolled_back' } }, 'billing'), undefined)
  assert.equal(successfulRelease({ ...entry, plan: { ...plan, artifact_sha256: digest('8') } }, 'billing'), undefined)
  const another = { ...entry, id: crypto.randomUUID() }
  assert.deepEqual(releaseDifferences(base, successfulRelease(another, 'billing')), [])
  const limits = { memory_mib: 128, cpu_milli: 500 }
  const edit = { limits, artifact_sha256: digest('6'), fragment_sha256: digest('7') }
  const modified = { ...manifest, target: { ...target, editable_limits: limits, stop_timeout_seconds: 15,
    versioned_readiness: true, host_sha256: digest('1') }, limit_edit: edit }
  const other = successfulRelease({ ...another, plan: { ...plan, artifact_sha256: edit.artifact_sha256,
    manifest: JSON.stringify(modified) } }, 'billing')
  assert.deepEqual(releaseDifferences(base, other), ['host', 'artifact', 'fragment', 'cpu', 'memory', 'timeout', 'readiness'])
  assert.equal(other.values.cpu, 500)
  assert.equal(other.values.memory, 128)
  assert.equal(other.values.readiness, 'versioned')
  assert.equal(releaseDifferences(base, { ...other, target: { ...other.target, name: 'other' } }), undefined)
})
