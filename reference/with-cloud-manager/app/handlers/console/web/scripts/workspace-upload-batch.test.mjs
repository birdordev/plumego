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
let queueWorkspaceUploads, transferQueuedUpload, workspaceUploadBatchLimit, createWorkspaceKey
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const folder = '/src/features/local-runtime/files/'
    ;({ queueWorkspaceUploads, transferQueuedUpload, workspaceUploadBatchLimit } =
      await server.ssrLoadModule(folder + 'workspace-upload-batch.ts'))
    ;({ createWorkspaceKey } = await server.ssrLoadModule(folder + 'workspace-crypto.ts'))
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
