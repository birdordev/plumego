import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { createServer } from 'vite'

const location = new URL('https://console.example.test/console?lang=en')
Object.defineProperty(globalThis, 'location', { value: location, configurable: true })
Object.defineProperty(globalThis, 'window', { value: { location }, configurable: true })
after(() => { delete globalThis.location; delete globalThis.window })

const cache = await mkdtemp(join(tmpdir(), 'plumego-connector-preflight-test.'))
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
let RepositoryAudit, repositoryAudit
let defineConnectorPreflight, localOperation, LimitSnapshot, limitObservation
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const { loadConsoleLocale } = await server.ssrLoadModule('/src/shared/i18n/runtime.ts')
    globalThis.document = { documentElement: {} }
    try { await loadConsoleLocale() } finally { delete globalThis.document }
    ;({ RepositoryAudit } = await server.ssrLoadModule('/src/features/local-runtime/protection/RepositoryAudit.tsx'))
    ;({ repositoryAudit } = await server.ssrLoadModule('/src/features/local-runtime/protection/schema.ts'))
    ;({ LimitSnapshot, limitObservation } = await server.ssrLoadModule('/src/features/local-runtime/delivery/container-lifecycle/LimitSnapshot.tsx'))
    ;({ localOperation } = await server.ssrLoadModule('/src/features/local-runtime/delivery/api.ts'))
    ;({ defineConnectorPreflight } = await server.ssrLoadModule('/src/features/local-runtime/delivery/connector-preflight-api.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}

const connector = '/v1/site'
const id = crypto.randomUUID()
const sha256 = 'a'.repeat(64)
const signal = new AbortController().signal
const expires_at = new Date(Date.now() + 60_000).toISOString()
const api = defineConnectorPreflight('project-release', undefined, (plan) => plan.kind === 'site-project-release')
const target = { name: 'billing', version: 'v1', action: 'deploy', generation: sha256, runtime: 'go',
  host_sha256: sha256, artifact_sha256: sha256, fragment_sha256: sha256,
  memory_mib: 64, cpu_milli: 300, readiness_probe: true }
const manifest = JSON.stringify({ target, previous_state: 'absent', intent_sha256: sha256 })
const plan = { kind: 'site-project-release', target: target.name, action: target.action, version: target.version,
  sha256, manifest, artifact_sha256: sha256, baseline_sha256: sha256 }
const operation = { id, plan, status: 'requested', requester: 'admin', created_at: new Date().toISOString() }

test('creation and polling reject a valid preflight belonging to another request', async (t) => {
  const input = { id, profile: sha256, generation: sha256 }
  let responseID = crypto.randomUUID()
  t.mock.method(globalThis, 'fetch', async () => Response.json({ data: { id: responseID, status: 'ready', expires_at, plan } }))
  await assert.rejects(api.preflight(connector, input, signal))
  await assert.rejects(api.status(connector, id, signal))
  responseID = id
  assert.equal((await api.preflight(connector, input, signal)).id, id)
  assert.equal((await api.status(connector, id, signal)).plan.sha256, sha256)
})

test('both submission and read-only reconciliation require the original ID and digest', async (t) => {
  let data
  const steps = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    steps.push([options.method, url, options.body])
    return Response.json({ data })
  })
  for (const wrong of [{ ...operation, id: crypto.randomUUID() }, { ...operation, plan: { ...plan, sha256: 'f'.repeat(64) } }]) {
    data = wrong
    await assert.rejects(api.submit(connector, id, sha256, signal))
    await assert.rejects(api.reconcile(connector, id, sha256, signal))
  }
  data = operation
  assert.equal((await api.submit(connector, id, sha256, signal)).id, id)
  assert.equal((await api.reconcile(connector, id, sha256, signal)).id, id)
  assert.deepEqual(steps.slice(-2), [
    ['POST', connector + '/project-release-preflights/' + id + '/submit', JSON.stringify({ sha256 })],
    ['GET', connector + '/operations/' + id, undefined],
  ])
})

test('Compose version rejection requires the approved probe and matching service evidence', () => {
  const release = { project: 'billing', action: 'install', version: 'v2', runtime: 'podman' }
  const spec = {
    readiness_version: 'v2',
    target: { ...release, template: 'web', loopback_port: 18982, generation: sha256, bundle_sha256: sha256 },
    resolved: { ...release, services: ['web'], config_sha256: sha256, engine_sha256: sha256, plan_sha256: sha256 },
    config_diff: { baseline: 'initial', changes: [] },
    instances_sha256: sha256, dependencies_sha256: sha256,
    images: [{ service: 'web', reference: 'localhost/web@sha256:' + sha256 }],
  }
  const approved = { ...plan, kind: 'compose', action: release.action, version: release.version, manifest: JSON.stringify(spec) }
  const service = { service: 'web', state: 'running', health: 'healthy', container_id: sha256, image_id: sha256 }
  const compose = { configuration_sha256: sha256, services: [service] }
  const receipt = { sha256, status: 'rejected', state: 'compose_version_mismatch', compose }
  const row = { ...operation, plan: approved, receipt, status: 'rejected' }
  assert.equal(localOperation.safeParse(row).success, true)
  for (const change of [{ receipt: { ...receipt, compose: undefined } }, { status: 'succeeded' },
    { receipt: { ...receipt, compose: { ...compose, services: [{ ...service, health: 'unknown' }] } } },
    { receipt: { ...receipt, compose: { ...compose, configuration_sha256: 'b'.repeat(64) } } },
    { plan: { ...approved, manifest: JSON.stringify({ ...spec, readiness_version: undefined }) } },
    { plan: { ...approved, manifest: JSON.stringify({ ...spec, readiness_version: 'v1' }) } }]) {
    assert.equal(localOperation.safeParse({ ...row, ...change }).success, false)
  }
})

test('Podman 配额快照显示层级硬上限，过期和失败样本不展示旧数值', () => {
  const sample = limitObservation.parse({
    observed_at: new Date().toISOString(), state: 'running',
    hierarchy: { cpu_quota_us: 25000, cpu_period_us: 100000, memory_bytes: 768 * 1048576,
      cpu_constrained: true, memory_constrained: true },
  })
  const render = (value) => renderToStaticMarkup(createElement(LimitSnapshot, {
    limits: { cpu_millis: 500, memory_mib: 1024 }, sample: value,
  }))
  assert.match(render(sample), /500 → 250 mCPU/)
  assert.match(render(sample), /1024 → 768/)
  assert.doesNotMatch(render({ ...sample, observed_at: new Date(0).toISOString() }), /250 mCPU/)
  assert.match(render({ observed_at: sample.observed_at, state: 'unavailable' }), /role="alert"/)
  assert.equal(limitObservation.safeParse({ ...sample, state: 'exited' }).success, false)
  assert.equal(limitObservation.safeParse({ ...sample, pid: 1 }).success, false)
})

test('仓库检查精确展示配额、保护阻断和过期状态，拒绝异常输入', () => {
  const usage = { snapshots: 2, max_snapshots: 2, published_bytes: '9007199254740993',
    staged_bytes: '2', retired_bytes: '4', max_bytes: '0', retention: true, protected: 1,
    unresolved_protected: 1, unverified: 1, candidates: 0, pending_reclaim: 0, blocked_reclaim: 0 }
  const audit = repositoryAudit.parse({ schedule: 'nightly', checked_at: new Date().toISOString(), state: 'complete', usage })
  const render = (value) => renderToStaticMarkup(createElement(RepositoryAudit, { audit: value, current: true }))
  const html = render(audit)
  assert.match(html, /9,007,199,254,740,999/)
  assert.match(html, /Quota reached/)
  assert.match(html, /Reclamation blocked/)
  assert.match(render({ ...audit, checked_at: new Date(0).toISOString() }), /Stale repository check/)
  assert.match(render({ ...audit, state: 'failed', usage: undefined }), /Check failed/)
  assert.equal(repositoryAudit.safeParse({ ...audit, state: 'failed' }).success, false)
  for (const change of [{ max_bytes: 'invalid' }, { max_bytes: '9223372036854775808' },
    { candidates: 2 }, { retention: false }, { path: '/private' }]) {
    assert.equal(repositoryAudit.safeParse({ ...audit, usage: { ...usage, ...change } }).success, false)
  }
})
