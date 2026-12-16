import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, beforeEach, test } from 'node:test'
import { createServer } from 'vite'

const location = new URL('https://console.example.test/console?lang=en')
Object.defineProperty(globalThis, 'location', { value: location, configurable: true })
Object.defineProperty(globalThis, 'window', { value: { location }, configurable: true })
after(() => { delete globalThis.location; delete globalThis.window })

const cache = await mkdtemp(join(tmpdir(), 'plumego-console-admission-test.'))
const modules = {}
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    for (const path of ['session/store.ts', 'operations/forms/submission.ts', 'operations/forms/attempts.ts',
      'catalog/launch/attempts.ts', 'catalog/launch/submit.ts', 'batches/receipt/api.ts', 'assets/clusters/nodes/drain-report.ts',
      'local-runtime/delivery/gateway-retirement.ts', 'local-runtime/delivery/api.ts', 'local-runtime/delivery/OperationReview.tsx',
      'local-runtime/delivery/compose-catalog.ts', 'local-runtime/delivery/compose/deployment-evidence.ts']) {
      Object.assign(modules, await server.ssrLoadModule('/src/features/' + path))
    }
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}
const { setSession, requestVersionedOperation, clearOperationAttempts, catalogAttempt, pendingCatalogLaunch,
  clearCatalogAttempts, sendCatalogLaunch, submitBatch, lookupBatchByKey, parseDrainReport, readGatewayRetirement, localPlan, parsePlan,
  composeCatalogTargets, readComposeCatalogManifest, readComposeVolumeCatalogManifest, composeDeploymentEvidence } = modules

const project = '/v1/tenants/lab/projects/compute'
const target = project + '/instance-operations'
const lookup = project + '/operations/by-idempotency-key'
const payload = '{"asset_id":"instance-1","action":"stop"}'
const receipt = { id: 'original-operation', status: 'queued', created_at: '2026-12-03T01:02:03Z' }
const response = (status, data) => data === undefined ? new Response(null, { status }) : Response.json({ data }, { status })
const lostResponse = () => { throw new TypeError('Failed to fetch') }
const session = { project: { id: 'compute', role: 'operator' }, profile: { principal: 'operator', tenant: 'lab', csrf: 'fixture-csrf' } }

test('accepts only the resource baseline appropriate for a Docker approval', () => {
  const base = { kind: 'site-docker-resource', target: 'engine', resource: 'private',
    sha256: 'a'.repeat(64), artifact_sha256: 'b'.repeat(64), baseline_sha256: 'c'.repeat(64) }
  const manifest = JSON.stringify({ reference: 'private-bridge', internal: true })
  const created = { ...base, action: 'create-network', manifest }
  assert.deepEqual(localPlan.parse(created), created)
  const removed = { ...base, action: 'remove-network',
    manifest: JSON.stringify({ reference: 'private-bridge', internal: true, identity: 'd'.repeat(64) }) }
  assert.deepEqual(localPlan.parse(removed), removed)
  assert.equal(localPlan.safeParse({ ...removed, manifest }).success, false)
  assert.equal(localPlan.safeParse({ ...created, manifest: removed.manifest }).success, false)
  assert.equal(localPlan.safeParse({ ...created, action: 'create-volume' }).success, false)
})

test('binds authenticated image approvals to the exact registry on both engines', () => {
  const registry = 'registry.example.test:5443'
  const reference = registry + '/team/app@sha256:' + 'd'.repeat(64)
  const manifest = JSON.stringify({ reference, registry })
  const base = { target: 'engine', resource: 'app', action: 'pull-image', manifest,
    sha256: 'a'.repeat(64), artifact_sha256: 'b'.repeat(64), baseline_sha256: 'c'.repeat(64) }
  for (const kind of ['site-docker-resource', 'site-podman-resource']) {
    const approved = { ...base, kind }
    assert.deepEqual(localPlan.parse(approved), approved)
    for (const badRegistry of ['other.example.test', 'registry.example.test', 'https://' + registry]) {
      const mismatched = JSON.stringify({ reference, registry: badRegistry })
      assert.equal(localPlan.safeParse({ ...approved, manifest: mismatched }).success, false)
    }
    assert.equal(localPlan.safeParse({ ...approved, action: 'remove-image' }).success, false)
  }
  const anonymous = { ...base, manifest: JSON.stringify({ reference }) }
  assert.equal(localPlan.safeParse({ ...anonymous, kind: 'site-podman-resource' }).success, false)
  assert.equal(localPlan.safeParse({ ...anonymous, kind: 'site-docker-resource' }).success, true)
  const { manifest: _manifest, ...legacy } = anonymous
  assert.equal(localPlan.safeParse({ ...legacy, kind: 'site-podman-resource' }).success, true)
})

test('reads the native site approval with three instance digests and keeps Compose plans compatible', () => {
  const base = { application: 'shop', release: 'v1', domains: ['shop.example.test'],
    recovery_point: 'before-retirement', recovery_sha256: 'a'.repeat(64), protect_until: '2027-01-12T08:00:00Z',
    reclaim_runtime: false }
  const native = { ...base, native_invocation_sha256: ['a', 'b', 'c'].map((char) => char.repeat(64)) }
  const scheduled = { ...native, native_reclaim_tree_sha256: 'd'.repeat(64) }
  const parse = (plan) => readGatewayRetirement(JSON.stringify(plan))

  assert.deepEqual(parse({ ...base, reclaim_runtime: true }), { ...base, reclaim_runtime: true })
  assert.deepEqual(parse(native), native)
  assert.deepEqual(parse(scheduled), scheduled)
  assert.equal(parse({ ...base, native_reclaim_tree_sha256: scheduled.native_reclaim_tree_sha256 }), undefined)
  assert.equal(parse({ ...native, reclaim_runtime: true }), undefined)
  assert.equal(parse({ ...native, native_invocation_sha256: native.native_invocation_sha256.slice(1) }), undefined)
})

test('lists only missing, registry-qualified images of an approved Compose release', () => {
  const hash = 'a'.repeat(64)
  const target = { project: 'shop', version: 'v1', template: 'web-postgres', runtime: 'docker', action: 'install',
    bundle_sha256: hash, generation: hash, loopback_port: 8443 }
  const resolved = { project: target.project, version: target.version, action: target.action, services: ['database', 'web'],
    engine_sha256: hash, config_sha256: hash, plan_sha256: hash }
  const plan = { target, resolved, instances_sha256: hash, dependencies_sha256: hash, images: [
    { service: 'database', reference: 'docker.io/library/postgres@sha256:' + hash },
    { service: 'web', reference: 'registry.example.test:5443/team/shop@sha256:' + hash },
  ], pull_images: ['web'] }
  const parse = (value) => readComposeCatalogManifest(JSON.stringify(value))
  assert.deepEqual(parse(plan), plan)
  const scoped = { ...target, key_version: 2, engine_sha256: hash }
  assert.deepEqual(parse({ ...plan, target: scoped })?.target, scoped)
  assert.equal(parse({ ...plan, target: { ...scoped, engine_sha256: 'b'.repeat(64) } }), undefined)
  assert.equal(parse({ ...plan, target: { ...target, key_version: 2 } }), undefined)
  for (const pending of [[], ['worker'], ['web', 'web'], ['web', 'database']]) {
    assert.equal(parse({ ...plan, pull_images: pending }), undefined)
  }
  assert.equal(parse({ ...plan, images: [plan.images[0], { service: 'web', reference: 'team/shop@sha256:' + hash }] }), undefined)
  assert.equal(parse({ ...plan, target: { ...target, action: 'stop' }, resolved: { ...resolved, action: 'stop' },
    current_config_sha256: hash }), undefined)
  const { pull_images: _pullImages, ...legacy } = plan
  assert.deepEqual(parse(legacy), legacy)
})

test('binds a Compose cleanup preview to its catalog volume and blocks direct plan import', () => {
  const hash = 'a'.repeat(64)
  const target = { project: 'shop', version: 'v1', template: 'web-postgres', runtime: 'podman', action: 'remove-volume',
    bundle_sha256: hash, generation: hash, loopback_port: 8443, volume: 'database' }
  const manifest = JSON.stringify({ target, name: 'shop-database', engine_sha256: hash })
  const plan = { kind: 'compose-volume', target: 'shop', version: 'v1', resource: 'database', action: 'remove-volume',
    sha256: hash, artifact_sha256: hash, baseline_sha256: hash, manifest }
  assert.deepEqual(composeCatalogTargets.parse({ [hash]: target }), { [hash]: target })
  assert.equal(readComposeVolumeCatalogManifest(manifest)?.name, 'shop-database')
  assert.deepEqual(localPlan.parse(plan), plan)
  assert.equal(localPlan.safeParse({ ...plan, resource: 'credentials' }).success, false)
  assert.equal(localPlan.safeParse({ ...plan, target: 'other-project' }).success, false)
  assert.equal(composeCatalogTargets.safeParse({ [hash]: { ...target, editable: true } }).success, false)
  assert.equal(parsePlan(JSON.stringify({ id: 'cleanup', plan })), undefined)
  const { manifest: _manifest, ...legacy } = plan
  assert.deepEqual(parsePlan(JSON.stringify({ id: 'cleanup', plan: legacy })), { id: 'cleanup', plan: legacy })
})

test('shows only public Compose values and validates observed deployment instances', () => {
  const hash = 'a'.repeat(64)
  const target = { project: 'shop', version: 'v2', template: 'static-site', runtime: 'docker',
    action: 'recreate', bundle_sha256: hash, generation: hash, loopback_port: 8443 }
  const resolved = { project: target.project, version: target.version, action: target.action,
    services: ['web'], engine_sha256: hash, config_sha256: hash, plan_sha256: hash }
  const diff = { baseline: 'verified', current_version: 'v1', changes: [
    { path: '/services/web/command', change: 'changed' },
    { path: '/services/web/environment/SITE_TITLE', before: 'Old title', after: 'New title', change: 'changed' },
  ] }
  const plan = { target, resolved, instances_sha256: hash, dependencies_sha256: hash, current_config_sha256: 'b'.repeat(64),
    images: [{ service: 'web', reference: 'registry.example.test/shop@sha256:' + hash }], config_diff: diff }
  const parse = (config_diff) => readComposeCatalogManifest(JSON.stringify({ ...plan, config_diff }))
  assert.deepEqual(parse(diff), plan)
  assert.equal(parse({ ...diff, changes: [{ path: '/services/web/command', change: 'changed', before: 'private command' }] }), undefined)
  assert.deepEqual(parse({ baseline: 'unavailable', changes: [] }).config_diff, { baseline: 'unavailable', changes: [] })
  assert.equal(parse({ baseline: 'unavailable', changes: diff.changes }), undefined)
  const observed = { configuration_sha256: hash, services: [
    { service: 'web', container_id: 'c'.repeat(64), image_id: 'd'.repeat(64), state: 'running', health: 'healthy' },
  ] }
  assert.deepEqual(composeDeploymentEvidence.parse(observed), observed)
  assert.equal(composeDeploymentEvidence.safeParse({ ...observed, services: [...observed.services, ...observed.services] }).success, false)
  assert.equal(composeDeploymentEvidence.safeParse({ ...observed,
    services: [{ ...observed.services[0], image_id: 'mutable-tag' }] }).success, false)
})

beforeEach(() => {
  setSession(session)
  clearOperationAttempts()
  clearCatalogAttempts()
})

function network(t, ...replies) {
  const calls = []
  const fetch = t.mock.method(globalThis, 'fetch', async (path, { method, body, headers, credentials }) => {
    calls.push({ path, method, body, key: headers.get('Idempotency-Key'), match: headers.get('If-Match'),
      csrf: headers.get('X-Console-CSRF'), credentials })
    const reply = replies.shift()
    return typeof reply === 'function' ? reply() : reply
  })
  return { calls, count: () => fetch.mock.callCount() }
}

function checkRead(call, key, path = lookup) {
  assert.deepEqual(call, { path, method: 'GET', body: undefined, key, match: null, csrf: null, credentials: 'same-origin' })
}

test('recovers an interrupted resource operation with one POST and a read-only lookup', async (t) => {
  const { calls, count } = network(t, lostResponse, response(200, receipt))
  assert.deepEqual(await requestVersionedOperation(target, payload, 7), receipt)
  assert.equal(count(), 2)
  assert.equal(calls[0].method, 'POST')
  assert.equal(calls[0].body, payload)
  assert.equal(calls[0].match, '"7"')
  assert.equal(calls[0].csrf, 'fixture-csrf')
  assert.ok(calls[0].key)
  checkRead(calls[1], calls[0].key)
})

test('opens a pending catalog launch by key once its committed operation is visible', async (t) => {
  const launch = catalogAttempt(project, project + '/catalog/templates/demo/launch', '{"version":1,"name":"demo"}', 'demo')
  const { calls, count } = network(t, response(202), response(404), response(200, receipt))
  await assert.rejects(sendCatalogLaunch(launch), /operations\.admission\.notVisible/)
  assert.equal(pendingCatalogLaunch(project), launch)
  assert.equal(count(), 2)
  assert.deepEqual(await sendCatalogLaunch(launch), receipt)
  assert.equal(count(), 3)
  assert.equal(calls[0].method, 'POST')
  checkRead(calls[1], launch.key)
  checkRead(calls[2], launch.key)
  assert.equal(pendingCatalogLaunch(project), undefined)
})

test('holds writes while readback is unavailable and reuses the original request after a primary miss', async (t) => {
  const { calls, count } = network(t, response(503), response(503), response(503), response(404), response(202, receipt))
  const submit = () => requestVersionedOperation(target, payload, 7)
  for (const expectedCount of [2, 3]) {
    await assert.rejects(submit(), { status: 503 })
    assert.equal(count(), expectedCount)
  }
  assert.deepEqual(await submit(), { id: receipt.id })
  assert.equal(count(), 5)
  assert.deepEqual(calls.slice(1, 4).map(({ method }) => method), ['GET', 'GET', 'GET'])
  for (const read of calls.slice(1, 4)) checkRead(read, calls[0].key)
  assert.deepEqual(calls[4], calls[0])
})

test('keeps definitive validation failures on the normal response path', async (t) => {
  const { count } = network(t, response(412))
  await assert.rejects(requestVersionedOperation(target, payload, 7), { status: 412 })
  assert.equal(count(), 1)
})

test('does not replay if the selected project or principal changes during readback', async (t) => {
  const { count } = network(t, lostResponse, response(404), () => {
    setSession({ ...session, project: { ...session.project, id: 'different-project' } })
    return response(404)
  })
  const submit = () => requestVersionedOperation(target, payload, 7)
  await assert.rejects(submit(), /operations\.admission\.notVisible/)
  await assert.rejects(submit(), /operations\.admission\.scopeChanged/)
  assert.equal(count(), 3)
})

test('keeps one submission in flight for the same original intent', async (t) => {
  let receive
  const result = new Promise((resolve) => { receive = resolve })
  const { count } = network(t, () => result)
  const first = requestVersionedOperation(target, payload, 7)
  await assert.rejects(requestVersionedOperation(target, payload, 7), /operations\.admission\.inProgress/)
  assert.equal(count(), 1)
  receive(response(202, receipt))
  assert.deepEqual(await first, { id: receipt.id })
})

const batchTarget = project + '/operation-batches'
const batchLookup = batchTarget + '/by-idempotency-key'
const batchKey = 'fixture-batch-key'
const batchReceipt = { id: 'original-batch', operations: [
  { id: 'op-b', asset_id: 'vm-b', action: 'start', status: 'queued' },
  { id: 'op-a', asset_id: 'vm-a', action: 'delete', status: 'awaiting_approval' },
] }

test('recovers all batch members in submission order after the POST response is lost', async (t) => {
  const { calls, count } = network(t, lostResponse, response(200, batchReceipt))
  const attempt = { target: batchTarget, body: '{"items":[{},{}]}', key: batchKey, running: false, uncertain: false }
  assert.deepEqual(await submitBatch(project, attempt), { receipt: batchReceipt, recovered: true })
  assert.equal(count(), 2)
  assert.equal(calls[0].method, 'POST')
  assert.equal(calls[0].path, batchTarget)
  assert.equal(calls[0].body, attempt.body)
  assert.equal(calls[0].key, batchKey)
  checkRead(calls[1], batchKey, batchLookup)
})

test('keeps the original batch body and key when explicitly retrying after a primary miss', async (t) => {
  const { calls, count } = network(t, lostResponse, response(404), response(503), response(404), response(202, batchReceipt))
  const attempt = { target: batchTarget, body: '{"items":[{},{}]}', key: batchKey, running: false, uncertain: false }
  await assert.rejects(submitBatch(project, attempt), /operations\.admission\.notVisible/)
  assert.equal(attempt.uncertain, true)
  await assert.rejects(submitBatch(project, attempt), { status: 503 })
  assert.equal(count(), 3)
  assert.deepEqual(await submitBatch(project, attempt), { receipt: batchReceipt, recovered: false })
  assert.equal(count(), 5)
  for (const call of calls.slice(1, 4)) checkRead(call, batchKey, batchLookup)
  assert.deepEqual(calls[4], calls[0])
})

test('manual batch lookup is read only and refuses an incomplete batch response', async (t) => {
  const { calls, count } = network(t, response(404), response(200, { ...batchReceipt, operations: [] }), response(200, batchReceipt))
  const read = () => lookupBatchByKey(project, batchKey, new AbortController().signal)
  await assert.rejects(read(), /batches\.lookup\.noReceipt/)
  await assert.rejects(read(), /ui\.wrong_data_format_for_service_returns/)
  assert.deepEqual(await read(), batchReceipt)
  assert.equal(count(), 3)
  for (const call of calls) checkRead(call, batchKey, batchLookup)
})

test('preserves approved drain storage bindings and blocks node-bound reports', () => {
  const node = { uid: 'node-uid', name: 'dev-node' }
  const snapshot = '37a6e040-3956-4abd-acbf-81b1b6085654'
  const cluster = { id: 'anchor-uid', account: 'development', region: 'local', ownership_revision: 3 }
  const digest = 'a'.repeat(64)
  const pod = { namespace: 'lab', name: 'db-0', uid: 'pod-uid', disposition: 'eligible', storage_fingerprint: digest }
  const report = {
    version: 1, tenant: 'lab', project: 'compute', account: cluster.account, region: cluster.region,
    cluster_id: cluster.id, snapshot, ownership_revision: '3',
    preview: { cordoned: true, node, outside_scope: 0, fingerprint: 'b'.repeat(64), pods: [pod] },
  }
  const parse = () => parseDrainReport(JSON.stringify(report), project, cluster, snapshot, node)
  assert.equal(parse().pods[0].storage_fingerprint, digest)
  pod.storage_fingerprint = 'invalid'
  assert.equal(parse(), undefined)
  delete pod.storage_fingerprint
  pod.disposition = 'blocked'
  pod.reason = 'persistent_volume_node_bound'
  assert.deepEqual(parse(), { storageBlocked: true })
  report.project = 'other'
  assert.equal(parse(), undefined)
})

test('native release approvals bind interrupted reloads, inactive installs and previous versions to their plan', () => {
  const hash = 'a'.repeat(64)
  const baseline = 'b'.repeat(64)
  const original = 'c'.repeat(64)
  const manifest = { mode: 'reload', host_sha256: hash, candidate_sha256: hash, current_version: 'v1',
    current_sha256: original, require_readiness_evidence: true }
  const plan = { kind: 'site-native-lnmp-release', action: 'deploy', target: 'website', version: 'v2', sha256: hash,
    artifact_sha256: hash, baseline_sha256: baseline, manifest: JSON.stringify(manifest) }
  const verify = (status, state, proof, expected, receiptStatus = status) => {
    const result = modules.localOperation.safeParse({ id: 'lnmp-reload', plan, status, requester: 'admin',
      created_at: '2026-12-03T01:02:03Z', receipt: { sha256: hash, status: receiptStatus, state, native_lnmp_release: proof } })
    assert.equal(result.success, expected, state + ' ' + result.error?.message)
  }
  const previous = { version: 'v1', artifact_sha256: original, runtime_sha256: baseline, observation_only: true, nginx_revision: hash }
  verify('rejected', 'previous_release_active', previous, true)
  verify('rejected', 'previous_release_active', { ...previous, runtime_sha256: hash }, false)
  verify('rejected', 'previous_release_active', { ...previous, observation_only: undefined }, false)
  for (const status of ['uncertain', 'approved', 'claimed']) verify(status, 'nginx_reload_pending', undefined, true, 'uncertain')
  verify('uncertain', 'nginx_reload_pending', previous, false)
  verify('succeeded', 'active', undefined, false)
  plan.manifest = JSON.stringify({ mode: 'install', host_sha256: hash, candidate_sha256: hash,
    require_readiness_evidence: true, require_withdrawal_evidence: true })
  verify('uncertain', 'nginx_reload_pending', undefined, false)
  const withdrawn = { version: 'v2', artifact_sha256: hash, runtime_sha256: baseline, units_withdrawn: true }
  verify('rejected', 'install_absent', withdrawn, true)
  verify('rejected', 'install_absent', { ...withdrawn, observation_only: true }, true)
  verify('rejected', 'install_absent', { ...withdrawn, nginx_revision: hash }, false)
  verify('succeeded', 'active', withdrawn, false)
})

test('offers interrupted Nginx cutover only to an independent approver after lease expiry', () => {
  const hash = 'a'.repeat(64)
  const expired = '2025-12-03T01:02:03Z'
  const plan = { kind: 'site-native-lnmp-release', action: 'deploy', target: 'website', version: 'v2', sha256: hash,
    artifact_sha256: hash, baseline_sha256: hash, manifest: JSON.stringify({ mode: 'reload', host_sha256: hash,
      candidate_sha256: hash, current_version: 'v1', current_sha256: 'b'.repeat(64), require_readiness_evidence: true }) }
  const entry = modules.localOperation.parse({ id: 'lnmp-reload', plan, status: 'uncertain', requester: 'admin',
    created_at: expired, write_authorized_at: expired, claim_until: expired,
    receipt: { sha256: hash, status: 'uncertain', state: 'nginx_reload_pending' } })
  const visible = (fields = {}) => renderToStaticMarkup(createElement(modules.OperationReview,
    { entry: { ...entry, ...fields }, target, saved: () => {} })).includes('native_lnmp_receipt.resume_reload')
  assert.equal(visible(), false)
  setSession({ ...session, project: { ...session.project, role: 'approver' } })
  assert.equal(visible(), true)
  assert.equal(visible({ requester: session.profile.principal }), false)
  assert.equal(visible({ write_authorized_at: undefined }), false)
  assert.equal(visible({ claim_until: '2099-01-01T00:00:00Z' }), false)
  assert.equal(visible({ status: 'claimed' }), false)
})
