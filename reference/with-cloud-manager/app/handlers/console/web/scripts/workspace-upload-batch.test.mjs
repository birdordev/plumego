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

const cache = await mkdtemp(join(tmpdir(), 'plumego-upload-batch-test.'))
let sendWorkspaceUpload, readUploadStatuses, ConsoleRequestError, discardUploadSelection
let queueWorkspaceUploads, prepareUploadBatch, transferQueuedUpload, workspaceUploadBatchLimit, createWorkspaceKey, submitUploadSelection, requestWorkspaceUploadApproval
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const folder = '/src/features/local-runtime/files/'
    ;({ queueWorkspaceUploads, prepareUploadBatch, transferQueuedUpload, workspaceUploadBatchLimit } =
      await server.ssrLoadModule(folder + 'workspace-upload-batch.ts'))
    ;({ discardUploadSelection } = await server.ssrLoadModule(folder + 'workspace-upload-discard.ts'))
    ;({ sendWorkspaceUpload } = await server.ssrLoadModule(folder + 'workspace-uploads.ts'))
    ;({ readUploadStatuses } = await server.ssrLoadModule(folder + 'workspace-upload-status.ts'))
    ;({ ConsoleRequestError } = await server.ssrLoadModule('/src/shared/api/requests.ts'))
    ;({ createWorkspaceKey } = await server.ssrLoadModule(folder + 'workspace-crypto.ts'))
    ;({ submitUploadSelection, requestWorkspaceUploadApproval } = await server.ssrLoadModule(folder + 'workspace-upload-approval.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}

const target = '/v1/tenants/lab/projects/demo/local-connectors/site/file-workspaces'
const signal = new AbortController().signal
const file = (name) => new File(['sample'], name)
const accept = async (_signal, run) => run()
const { publicKey } = await createWorkspaceKey()
const site = { name: 'releases', generation: 'a'.repeat(64), write_public_key: publicKey, write_actions: ['upload'] }

test('keeps file order and rejects duplicate names or a selection beyond the batch limit', () => {
  const files = Array.from({ length: workspaceUploadBatchLimit }, (_, i) => file('item-' + i))
  assert.deepEqual(queueWorkspaceUploads(files).map(({ file }) => file), files)
  assert.throws(() => queueWorkspaceUploads([...files, file('extra')]))
  assert.throws(() => queueWorkspaceUploads([file('same'), file('same')]))
})

test('saves the checkpoint before starting the upload and refuses to dispatch without durable storage', async (t) => {
  const call = t.mock.method(globalThis, 'fetch', async () => { assert.fail('Unexpected network request') })
  const store = { exclusive: accept, addBatch: async () => false }
  await assert.rejects(prepareUploadBatch(target, site, '.', queueWorkspaceUploads([file('a.txt')]), store, signal, () => {}),
    /upload_checkpoint_warning/)
  assert.equal(call.mock.callCount(), 0)
})

test('prepares every draft before dispatch and rechecks deletion between queue entries', async (t) => {
  const call = t.mock.method(globalThis, 'fetch', async () => { assert.fail('Unexpected network request') })
  let saved = []
  const store = { exclusive: accept, addBatch: async (values) => { saved = values; return true },
    list: async () => saved, load: async (id) => saved.find((item) => item.manifest.id === id) }
  const files = [file('a.txt'), file('b.txt')]
  const prepare = (entries) => prepareUploadBatch(target, site, 'dist', entries, store, signal, () => {})
  await prepare(queueWorkspaceUploads(files))
  assert.deepEqual(saved.map(({ manifest }) => manifest.path), ['dist/a.txt', 'dist/b.txt'])
  const restored = await prepare(queueWorkspaceUploads(files.toReversed(), saved))
  assert.deepEqual(restored.map(({ upload }) => upload.manifest.id), saved.map(({ manifest }) => manifest.id))
  await assert.rejects(prepare(queueWorkspaceUploads([files[0], new File(['change'], 'b.txt')], saved)), /upload_resume_mismatch/)
  saved.pop()
  await assert.rejects(transferQueuedUpload(restored[1].upload, store, signal, () => {}), /upload_draft_changed/)
  assert.equal(call.mock.callCount(), 0)
})

test('invalid or cancelled batches do not leave a partial draft list', async () => {
  const store = { exclusive: accept, addBatch: async () => assert.fail('Unexpected storage write') }
  const entries = queueWorkspaceUploads([file('a.txt'), file('.hidden')])
  await assert.rejects(prepareUploadBatch(target, site, '.', entries, store, signal, () => {}), /upload_invalid/)
  const job = new AbortController()
  await assert.rejects(prepareUploadBatch(target, site, '.', entries, store, job.signal, () => job.abort()), { name: 'AbortError' })
})

const approvalID = '7d9b86c6-773f-4db4-b665-c2e614de0611'
const approvalDraft = { manifest: { id: approvalID, path: 'release.tar', size: 6 }, expiresAt: Date.now() + 60_000 }
const approvalStatus = (offset, submitted = false) => Response.json({
  data: { id: approvalID, next_offset: offset, submitted, expires_at: new Date(approvalDraft.expiresAt).toISOString() },
})

test('分段回执丢失时只核对一次，不能跨草稿期限或跳过限流', async (t) => {
  const expires = '2030-01-01T00:00:00.123456Z'
  const snapshot = (offset, extra) => Response.json({
    data: { id: approvalID, next_offset: offset, submitted: false, expires_at: expires, ...extra },
  })
  for (const [name, response, read, success] of [
    ['网络断开但已持久化', () => { throw new Error('offline') }, () => snapshot(6), true],
    ['服务端错误但已持久化', () => new Response(null, { status: 503 }), () => snapshot(6), true],
    ['尚未写入', () => new Response(null, { status: 502 }), () => snapshot(0)],
    ['期限变化', () => new Response(null, { status: 502 }), () => snapshot(6, { expires_at: '2030-01-01T00:00:00.123457Z' })],
    ['已提交', () => new Response(null, { status: 502 }), () => snapshot(6, { submitted: true })],
    ['只读失败', () => new Response(null, { status: 502 }), () => new Response(null, { status: 403 })],
    ['权限拒绝', () => new Response(null, { status: 403 })],
    ['限流', () => new Response(null, { status: 429 })],
    ['成功回执编号冲突', () => snapshot(6, { id: crypto.randomUUID() })],
    ['主动暂停', (job) => { job.abort(); throw job.signal.reason }],
  ]) {
    await t.test(name, async (t) => {
      const job = new AbortController()
      const progress = [], methods = []
      const draft = { ...approvalDraft, target, part: { offset: 0, sealed: {} } }
      t.mock.method(globalThis, 'fetch', async (_path, { method }) => {
        methods.push(method)
        if (method === 'POST') return snapshot(0)
        if (method === 'PUT') return response(job)
        return read()
      })
      const result = sendWorkspaceUpload(draft, async (offset) => { progress.push(offset) }, job.signal)
      if (success) await result
      else await assert.rejects(result)
      assert.deepEqual(methods, read ? ['POST', 'PUT', 'GET'] : ['POST', 'PUT'])
      assert.deepEqual(progress, success ? [0, 6] : [0])
      assert.equal(Boolean(draft.part), !success)
    })
  }
})

test('leaves unfinished uploads untouched when requesting approvals', async (t) => {
  const call = t.mock.method(globalThis, 'fetch', async (_path, init) => {
    assert.equal(init.method, 'GET')
    return approvalStatus(0)
  })
  const store = { exclusive: accept, load: async () => approvalDraft,
    write: async () => assert.fail('Incomplete checkpoint changed'),
    remove: async () => assert.fail('Incomplete checkpoint removed') }
  await assert.rejects(requestWorkspaceUploadApproval(target, site, approvalID, store, signal))
  assert.equal(call.mock.callCount(), 1)
})

test('persists recovery first and reconciles a lost submission response using the original ID', async (t) => {
  const steps = []
  const route = target + '/uploads/' + approvalID
  let submitted = false
  t.mock.method(globalThis, 'fetch', async (path, init) => {
    steps.push([init.method, path])
    if (init.method === 'POST') {
      submitted = true
      throw new Error('fixture response lost')
    }
    return approvalStatus(6, submitted)
  })
  const store = { exclusive: accept, load: async () => approvalDraft,
    write: async (draft) => {
      assert.equal(draft.manifest.id, approvalID)
      assert.ok(draft.recoverUntil > draft.expiresAt)
      steps.push(['retain', draft.manifest.id])
      return true
    },
    remove: async (id) => { steps.push(['clear', id]) } }
  assert.deepEqual(await requestWorkspaceUploadApproval(target, site, approvalID, store, signal),
    { id: approvalID, checkpointRetained: false })
  assert.deepEqual(steps, [['GET', route], ['retain', approvalID], ['POST', route + '/submit'], ['GET', route], ['clear', approvalID]])
})

test('matches a reopened selection in draft order and never silently replaces missing or ambiguous originals', () => {
  const saved = ['dist/b.txt', 'dist/a.txt'].map((path) => ({
    manifest: { id: crypto.randomUUID(), path, size: 6 }, expiresAt: Date.now() + 60_000,
  }))
  const files = [file('a.txt'), file('b.txt')]
  const queue = queueWorkspaceUploads(files, saved)
  assert.deepEqual(queue.map((item) => item.checkpoint), saved)
  assert.deepEqual(queue.map((item) => item.file.name), ['b.txt', 'a.txt'])
  assert.throws(() => queueWorkspaceUploads(files.slice(0, 1), saved))
  assert.throws(() => queueWorkspaceUploads(files, [saved[0], saved[0]]))
  assert.throws(() => queueWorkspaceUploads([file('a.txt'), file('c.txt')], saved))
})

test('a locally prepared draft without a server reservation stays resumable and cannot be submitted', async (t) => {
  const call = t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 404 }))
  const store = { exclusive: accept, load: async () => approvalDraft,
    remove: async () => assert.fail('Removed a draft waiting for quota') }
  await assert.rejects(requestWorkspaceUploadApproval(target, site, approvalID, store, signal), /upload_approval_incomplete/)
  assert.equal(call.mock.callCount(), 1)
})

test('rechecks receipt recovery and upload identity after another tab changes the selection', async () => {
  let saved
  const store = { exclusive: accept, addBatch: async (items) => { saved = items[0]; return true } }
  const [{ upload }] = await prepareUploadBatch(target, site, '.', queueWorkspaceUploads([file('statement.txt')]), store, signal, () => {})
  for (const updated of [{ ...saved, recoverUntil: Date.now() + 60_000 },
    { ...saved, manifest: { ...saved.manifest, path: 'other/statement.txt' } }, { ...saved, expiresAt: Date.now() - 1000 }]) {
    await assert.rejects(transferQueuedUpload(upload, { ...store, load: async () => updated }, signal, () => {}), /upload_draft_changed/)
  }
})

test('pauses approval writes on refusal or uncertain receipt and preserves remaining drafts', async (t) => {
  const next = { ...approvalDraft, manifest: { ...approvalDraft.manifest, id: crypto.randomUUID() } }
  const store = { exclusive: accept, load: async (id) => {
    assert.equal(id, approvalID)
    return approvalDraft
  }, write: async () => true }
  for (const status of [401, 403, 409, 429, 503]) {
    const call = t.mock.method(globalThis, 'fetch', async (_path, init) =>
      init.method === 'GET' ? approvalStatus(6) : new Response(null, { status }))
    const results = []
    for await (const result of submitUploadSelection(target, site, [approvalDraft, next], store, signal)) results.push(result)
    assert.equal(results.length, 1)
    assert.equal(results[0].failure.status, status)
    assert.equal(results[0].remaining, 1)
    assert.equal(call.mock.callCount(), status === 503 ? 3 : 2)
    call.mock.restore()
  }
})

test('skips an incomplete draft and recovers the next receipt without submitting again', async (t) => {
  const first = { ...approvalDraft, manifest: { ...approvalDraft.manifest, id: crypto.randomUUID() } }
  const store = { exclusive: accept, load: async (id) => id === approvalID ? approvalDraft : first,
    remove: async (id) => assert.equal(id, approvalID) }
  t.mock.method(globalThis, 'fetch', async (path, init) => {
    assert.equal(init.method, 'GET')
    return path.endsWith(approvalID) ? approvalStatus(6, true) : new Response(null, { status: 404 })
  })
  const results = []
  for await (const result of submitUploadSelection(target, site, [first, approvalDraft], store, signal)) results.push(result)
  assert.deepEqual(results.map((result) => result.kind), ['failed', 'submitted'])
  assert.equal(results[0].remaining, 0)
  assert.equal(results[1].receipt.id, approvalID)
})

test('reads at most three checkpoints concurrently and distinguishes missing drafts from uncertain approvals', async () => {
  const entries = Array.from({ length: 8 }, (_, id) => ({ manifest: { id, size: id === 0 ? 0 : 10 }, recoverUntil: id === 4 ? 1 : undefined }))
  let active = 0, peak = 0
  const results = []
  await readUploadStatuses(target, entries, signal, (id, state) => { results[id] = state.kind }, async (_, { id }) => {
    peak = Math.max(peak, ++active)
    await Promise.resolve()
    active--
    if (id === 3 || id === 4) throw new ConsoleRequestError(404, 'missing')
    if (id === 5) throw new ConsoleRequestError(403, 'denied')
    return { submitted: id === 2, next_offset: id === 2 || id === 6 ? 10 : 0 }
  })
  assert.equal(peak, 3)
  assert.deepEqual(results, ['ready', 'partial', 'submitted', 'missing', 'error', 'error', 'ready', 'partial'])
})

test('aborting a queue refresh drops late responses and cancels pending reads', async () => {
  const controller = new AbortController()
  let started = 0, reported = 0
  const entries = Array(10).fill({ manifest: { id: 'draft', size: 1 } })
  await assert.rejects(readUploadStatuses(target, entries, controller.signal, () => reported++, async () => {
    started++
    await Promise.resolve()
    controller.abort()
    return { submitted: false, next_offset: 1 }
  }), { name: 'AbortError' })
  assert.equal(started, 3)
  assert.equal(reported, 0)
})

test('批量撤销在锁内复查进度，保留已提交、已续传及待对账的草稿', async (t) => {
  for (const scenario of ['submitted', 'progress', 'uncertain', 'changed', 'denied', 'conflict', 'lost']) {
    const saved = scenario === 'uncertain' ? { ...approvalDraft, recoverUntil: Date.now() + 60000 }
      : scenario === 'changed' ? { ...approvalDraft, manifest: { ...approvalDraft.manifest, path: 'moved' } } : approvalDraft
    const removed = []
    const store = { exclusive: accept, load: async () => saved, remove: async (id) => removed.push(id) }
    const calls = []
    const fetch = t.mock.method(globalThis, 'fetch', async (_, init) => {
      calls.push(init.method)
      if (scenario === 'denied') return new Response(null, { status: 403 })
      if (init.method === 'DELETE') return new Response(null, { status: scenario === 'lost' ? 503 : 409 })
      return approvalStatus(6, scenario === 'submitted')
    })
    const statuses = { [approvalID]: scenario === 'progress' ? { kind: 'partial', offset: 0 } : { kind: 'ready', offset: 6 } }
    const results = []
    const next = { ...approvalDraft, manifest: { ...approvalDraft.manifest, id: crypto.randomUUID() } }
    for await (const result of discardUploadSelection(target, site, [approvalDraft, next], statuses, store, signal)) results.push(result)
    assert.equal(results.length, 1)
    assert.equal(results[0].kind, 'failed')
    assert.equal(results[0].remaining, 1)
    assert.deepEqual(removed, [])
    assert.deepEqual(calls, ['changed', 'uncertain'].includes(scenario) ? []
      : ['conflict', 'lost'].includes(scenario) ? ['GET', 'DELETE'] : ['GET'])
    fetch.mock.restore()
  }
})

test('服务端草稿不存在时仍核验撤销回执，清理失败须可感知', async (t) => {
  const calls = []
  t.mock.method(globalThis, 'fetch', async (_, init) => {
    calls.push(init.method)
    return init.method === 'GET' ? new Response(null, { status: 404 }) : Response.json({ data: { id: approvalID } })
  })
  const failure = new Error('storage unavailable')
  const store = { exclusive: accept, load: async () => approvalDraft, remove: async () => { throw failure } }
  const results = []
  const statuses = { [approvalID]: { kind: 'missing' } }
  for await (const result of discardUploadSelection(target, site, [approvalDraft], statuses, store, signal)) results.push(result)
  assert.deepEqual(calls, ['GET', 'DELETE'])
  assert.equal(results[0].failure, failure)
})
