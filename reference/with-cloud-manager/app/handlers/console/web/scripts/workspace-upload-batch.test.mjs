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
let queueWorkspaceUploads, transferQueuedUpload, workspaceUploadBatchLimit, createWorkspaceKey, requestWorkspaceUploadApproval
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const folder = '/src/features/local-runtime/files/'
    ;({ queueWorkspaceUploads, transferQueuedUpload, workspaceUploadBatchLimit } =
      await server.ssrLoadModule(folder + 'workspace-upload-batch.ts'))
    ;({ createWorkspaceKey } = await server.ssrLoadModule(folder + 'workspace-crypto.ts'))
    ;({ requestWorkspaceUploadApproval } = await server.ssrLoadModule(folder + 'workspace-upload-approval.ts'))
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
  const store = { exclusive: accept, write: async () => false }
  await assert.rejects(transferQueuedUpload(target, site, '.', { file: file('a.txt'), offset: 0 }, store, signal, () => {
    assert.fail('Unsaved checkpoint reported as durable')
  }))
  assert.equal(call.mock.callCount(), 0)
})

test('does not create a replacement for a stale or removed checkpoint', async (t) => {
  const call = t.mock.method(globalThis, 'fetch', async () => { assert.fail('Unexpected network request') })
  let deletedID
  const entry = { file: file('a.txt'), offset: 0, checkpoint: { manifest: { id: crypto.randomUUID() } } }
  const store = { exclusive: accept, load: async (id) => { deletedID = id } }
  await assert.rejects(transferQueuedUpload(target, site, '.', entry, store, signal, () => {
    assert.fail('Expired checkpoint reset without consent')
  }))
  assert.equal(deletedID, entry.checkpoint.manifest.id)
  assert.equal(call.mock.callCount(), 0)
})

const approvalID = '7d9b86c6-773f-4db4-b665-c2e614de0611'
const approvalDraft = { manifest: { id: approvalID, path: 'release.tar', size: 6 }, expiresAt: Date.now() + 60_000 }
const approvalStatus = (offset, submitted = false) => Response.json({
  data: { id: approvalID, next_offset: offset, submitted, expires_at: new Date(approvalDraft.expiresAt).toISOString() },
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
