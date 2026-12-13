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

const cache = await mkdtemp(join(tmpdir(), 'plumego-workspace-stream-test.'))
let transferWorkspaceDownload, writeWorkspaceDownload, rangeSize
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const folder = '/src/features/local-runtime/files/'
    ;({ transferWorkspaceDownload, writeWorkspaceDownload } = await server.ssrLoadModule(folder + 'workspace-download-transfer.ts'))
    ;({ workspaceRangeSize: rangeSize } = await server.ssrLoadModule(folder + 'api.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}

const revision = 'a'.repeat(64)
const size = 5 * rangeSize + 3
const part = (offset, current = revision, bytes = size) =>
  ({ revision: current, offset, size: bytes, body: new Uint8Array(Math.min(rangeSize, bytes - offset)).fill(offset / rangeSize) })

function saveTarget() {
  const result = { contents: [], committed: false, aborted: false }
  return {
    result,
    handle: { async createWritable(options) {
      assert.deepEqual(options, { keepExistingData: false, mode: 'exclusive' })
      return {
        async write(bytes) { result.contents.push([bytes.length, bytes[0]]) },
        async close() { result.committed = true },
        async abort() { result.aborted = true },
      }
    } },
  }
}

test('resumes at a durable offset and writes ordered ranges with a bounded request window', async () => {
  const { handle, result } = saveTarget()
  const state = { offset: rangeSize, size, revision }
  const signal = new AbortController().signal
  const offsets = []
  let running = 0
  let maxRunning = 0
  await writeWorkspaceDownload(handle, signal, async (write) => {
    await write(part(0).body)
    await transferWorkspaceDownload(state, size, async (offset, version) => {
      assert.equal(version, revision)
      offsets.push(offset)
      maxRunning = Math.max(maxRunning, ++running)
      await new Promise((resolve) => setTimeout(resolve, offset === rangeSize ? 10 : 0))
      running--
      return part(offset)
    }, (range) => write(range.body), signal)
  })
  assert.equal(maxRunning, 4)
  assert.deepEqual(offsets, Array.from({ length: 5 }, (_, index) => (index + 1) * rangeSize))
  assert.deepEqual(result.contents, [[rangeSize, 0], [rangeSize, 1], [rangeSize, 2],
    [rangeSize, 3], [rangeSize, 4], [3, 5]])
  assert.equal(result.committed, true)
  assert.equal(result.aborted, false)
})

test('never closes the destination after a stale checkpoint or an aborted transfer', async () => {
  const stale = saveTarget()
  const signal = new AbortController().signal
  await assert.rejects(writeWorkspaceDownload(stale.handle, signal, (write) =>
    transferWorkspaceDownload({ offset: size, size, revision }, size,
      async (offset) => part(offset, 'b'.repeat(64)), (range) => write(range.body), signal)))
  assert.equal(stale.result.aborted, true)
  assert.equal(stale.result.committed, false)

  const paused = saveTarget()
  const controller = new AbortController()
  await assert.rejects(writeWorkspaceDownload(paused.handle, controller.signal, (write) =>
    transferWorkspaceDownload({ offset: 0 }, size, async (offset) => part(offset), async (range) => {
      await write(range.body)
      controller.abort()
    }, controller.signal)), { name: 'AbortError' })
  assert.equal(paused.result.aborted, true)
  assert.equal(paused.result.committed, false)
})

test('the buffered download rejects a file that grew beyond its limit before retaining any bytes', async () => {
  const signal = new AbortController().signal
  await assert.rejects(transferWorkspaceDownload({ offset: 0 }, rangeSize, async (offset) => part(offset),
    async () => assert.fail('oversized data reached the buffered sink'), signal))
})
