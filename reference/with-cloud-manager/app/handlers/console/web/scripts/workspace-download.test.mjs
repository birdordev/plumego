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
let addWorkspaceFiles, workspaceSelectionState, verifySelectedFile
let sealManifest, readManifest, downloadWorkspaceBatch, transferWorkspaceDownload, writeWorkspaceDownload, sealDownloadIndex, decodeDownloadIndex, rangeSize
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const folder = '/src/features/local-runtime/files/'
    ;({ addWorkspaceFiles, workspaceSelectionState, verifySelectedFile } = await server.ssrLoadModule(folder + 'workspace-selection.ts'))
    ;({ transferWorkspaceDownload, writeWorkspaceDownload } = await server.ssrLoadModule(folder + 'workspace-download-transfer.ts'))
    ;({ sealManifest, readManifest } = await server.ssrLoadModule(folder + 'workspace-download-manifests.ts'))
    ;({ downloadWorkspaceBatch } = await server.ssrLoadModule(folder + 'workspace-download-batch.ts'))
    ;({ workspaceRangeSize: rangeSize } = await server.ssrLoadModule(folder + 'api.ts'))
    ;({ sealDownloadIndex, decodeDownloadIndex } = await server.ssrLoadModule(folder + 'workspace-download-index.ts'))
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

test('滑动窗口绕过慢尾段，按偏移写入并限制未提交分段', async () => {
  for (const slow of [0, 3]) {
    const reads = [], writes = []
    let release
    const gate = new Promise((resolve) => { release = resolve })
    const transfer = transferWorkspaceDownload({ offset: 0, size, revision }, size, async (offset) => {
      reads.push(offset / rangeSize)
      if (offset === slow * rangeSize) await gate
      return part(offset)
    }, async (range) => { writes.push(range.offset / rangeSize) }, new AbortController().signal)
    await new Promise((resolve) => setImmediate(resolve))
    try {
      assert.deepEqual(reads, slow ? [0, 1, 2, 3, 4, 5] : [0, 1, 2, 3])
      assert.deepEqual(writes, slow ? [0, 1, 2] : [])
    } finally {
      release()
      await transfer
    }
    assert.deepEqual(writes, [0, 1, 2, 3, 4, 5])
  }
})

test('读取或落盘失败后等待预读释放，重试从连续写入的末尾开始', async () => {
  for (const writeFailure of [false, true]) {
    const state = { offset: 0, size, revision }
    const released = []
    const failure = new Error('interrupted')
    const signal = new AbortController().signal
    await assert.rejects(transferWorkspaceDownload(state, size, async (offset, _, requestSignal) => {
      if (offset === 0) return part(offset)
      if (offset === rangeSize && !writeFailure) throw failure
      await new Promise((resolve) => requestSignal.addEventListener('abort', resolve, { once: true }))
      await new Promise((resolve) => setImmediate(resolve))
      released.push(offset / rangeSize)
      throw requestSignal.reason
    }, async () => { if (writeFailure) throw failure }, signal), failure)
    assert.deepEqual(released, writeFailure ? [1, 2, 3] : [2, 3])
    assert.equal(state.offset, writeFailure ? 0 : rangeSize)
    const resumed = []
    await transferWorkspaceDownload(state, size, async (offset) => {
      resumed.push(offset / rangeSize)
      return part(offset)
    }, async () => {}, signal)
    assert.deepEqual(resumed, writeFailure ? [0, 1, 2, 3, 4, 5] : [1, 2, 3, 4, 5])
    assert.equal(state.offset, size)
  }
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

test('encrypts checkpoint paths and rejects expired or mismatched workspace entries', async () => {
  const identity = { id: 'workspace:a', key: await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt']) }
  const entry = { path: 'private/report.csv', size: rangeSize * 2, offset: rangeSize, expiresAt: Date.now() + 60_000 }
  const row = await sealDownloadIndex(identity, 'transfer', entry)
  assert.equal('path' in row, false)
  assert.deepEqual(await decodeDownloadIndex(identity, row), entry)
  assert.equal(await decodeDownloadIndex({ ...identity, id: 'workspace:b' }, row), undefined)
  assert.equal(await decodeDownloadIndex(identity, { ...row, expiresAt: Date.now() - 1 }), undefined)
  await assert.rejects(crypto.subtle.decrypt({ name: 'AES-GCM', iv: row.iv }, identity.key, row.ciphertext))
})

const batch = (file, items) => ({
  target: '/files', site: { name: 'lab', generation: revision, read_paths: ['reports'] }, file, items,
  signal: new AbortController().signal, progress() {}, cacheWarning() {},
})

test('rejects ambiguous ZIP names, forbidden paths and size overruns before opening any file', async () => {
  for (const paths of [['reports/A', 'reports/a'], ['reports/CON.txt'], ['reports/../escape'], ['other/file'],
    ['reports/test:stream'], ['reports/é', 'reports/e\u0301'], ['reports/end.']]) {
    let opened = false
    await assert.rejects(downloadWorkspaceBatch(batch({}, paths.map((path) => ({ path, size: 1 }))),
      undefined, async () => { opened = true }))
    assert.equal(opened, false)
  }
  const items = [1, 2, 3].map((n) => ({ path: 'reports/' + n, size: 256 * 1024 ** 2 }))
  await assert.rejects(downloadWorkspaceBatch(batch({}, items)), /file/i)
})

test('batch resumes an encrypted prefix, commits UTF-8 ZIP records and only then releases checkpoints', async () => {
  const result = []
  const chunks = []
  const file = { createWritable: async () => ({
    write: async (bytes) => chunks.push(Buffer.from(bytes)),
    close: async () => result.push('commit'), abort: async () => result.push('abort'),
  }) }
  const items = [{ path: 'reports/空.txt', size: 0 }, { path: 'reports/a', size: rangeSize + 3 }]
  const open = async (_, site, path) => ({
    exclusive: async (signal, task) => { result.push(path); await task() },
    scan: async (signal, consume) => {
      if (path !== 'reports/a') return { offset: 0 }
      await consume(part(0).body)
      return { offset: rangeSize, size: rangeSize + 3, revision }
    },
    append: async () => true, close() {}, clear: async () => result.push('clear'),
  })
  await downloadWorkspaceBatch(batch(file, items), async (_, site, path, offset, version) => {
    if (path === 'reports/a') {
      assert.equal(offset, rangeSize)
      assert.equal(version, revision)
      return part(offset, version, rangeSize + 3)
    }
    return part(0, revision, 0)
  }, open)
  assert.deepEqual(result, ['reports/a', 'reports/空.txt', 'commit', 'clear', 'clear'])
  const zip = Buffer.concat(chunks)
  assert.equal(zip.readUInt32LE(), 0x04034b50)
  assert.equal(zip.readUInt32LE(zip.length - 22), 0x06054b50)
  assert.equal(zip.readUInt16LE(zip.length - 12), 2)
  assert.ok(zip.includes(Buffer.from('空.txt')))
})

test('batch aborts the destination and retains every checkpoint if another file changes', async () => {
  const { handle, result } = saveTarget()
  let cleared = 0
  let closed = 0
  const open = async () => ({
    exclusive: async (signal, task) => task(), scan: async () => ({ offset: 0 }), append: async () => true,
    clear: async () => { cleared++ }, close: () => { closed++ },
  })
  const items = ['reports/a', 'reports/b'].map((path) => ({ path, size: 1 }))
  await assert.rejects(downloadWorkspaceBatch(batch(handle, items),
    async (_, site, path) => part(0, revision, path === 'reports/a' ? 1 : 2), open))
  assert.equal(result.committed, false)
  assert.equal(result.aborted, true)
  assert.equal(cleared, 0)
  assert.equal(closed, 2)
})

test('ZIP manifests bind the entire file selection, scope, expiry and batch ID to the encryption key', async () => {
  const key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
  const otherKey = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, ['encrypt', 'decrypt'])
  const entry = { id: crypto.randomUUID(), expiresAt: Date.now() + 60000,
    items: [{ path: 'files/private.bin', size: 999 }, { path: 'files/空.txt', size: 0 }] }
  const site = { read_paths: ['files'] }
  const row = await sealManifest('scope', key, entry)
  assert.ok(!Buffer.from(row.payload).includes('private.bin'))
  assert.deepEqual(await readManifest('scope', key, site, row), entry)
  assert.equal(await readManifest('other', key, site, row), undefined)
  assert.equal(await readManifest('scope', key, { read_paths: ['files/private.bin'] }, row), undefined)
  assert.equal(await readManifest('scope', key, site, { ...row, expiresAt: Date.now() - 1 }), undefined)
  await assert.rejects(readManifest('scope', otherKey, site, row))
  await assert.rejects(readManifest('scope', key, site, { ...row, id: crypto.randomUUID() }))
  await assert.rejects(readManifest('scope', key, site, { ...row, expiresAt: row.expiresAt + 1 }))
  new Uint8Array(row.payload)[0] ^= 1
  await assert.rejects(readManifest('scope', key, site, row))
})

test('directory selection keeps hidden files, deduplicates page results and stops at the batch limit', () => {
  const first = [{ path: 'site/index.html', size: 3 }, { path: 'site/empty', size: 0 }]
  const second = Array.from({ length: 25 }, (_, i) => ({ path: 'site/file' + i, size: 1 }))
  const state = workspaceSelectionState(first, second)
  assert.equal(state.hidden, 2)
  assert.equal(state.pending.length, 18)
  const selection = addWorkspaceFiles(first, [...first, ...second])
  assert.equal(selection.length, 20)
  assert.equal(workspaceSelectionState(selection, first).bytes, 21)
  assert.deepEqual(workspaceSelectionState(selection, second).withoutPage, first)
  assert.deepEqual(workspaceSelectionState(selection, []).withoutPage, selection)
  assert.equal(workspaceSelectionState(selection, second).pending.length, 0)
  assert.equal(first.length, 2)
})

test('directory selection blocks changed sizes and directories and checks off-page sources before drafting', async () => {
  const file = { path: 'site/data', size: 10 }
  for (const size of [-1, 0, 11]) {
    const newListing = [{ path: file.path, size }]
    assert.equal(workspaceSelectionState([file], newListing).changed, true)
    assert.deepEqual(addWorkspaceFiles([file], newListing), [file])
  }
  const signal = new AbortController().signal
  const read = async (_, site, path, received) => {
    assert.equal(path, file.path)
    assert.equal(received, signal)
    return { sha256: revision, size: 11 }
  }
  await assert.rejects(verifySelectedFile('/files', {}, file, signal, read))
  assert.equal((await verifySelectedFile('/files', {}, { ...file, size: 11 }, signal, read)).size, 11)
})

test('single downloads reject size changes before consuming a new or cached range', async () => {
  const signal = new AbortController().signal
  for (const expected of [0, size - 1, size + 1]) {
    let reads = 0, writes = 0
    for (const state of [{ offset: 0 }, { size, offset: rangeSize, revision }, { size, offset: size, revision }]) {
      await assert.rejects(transferWorkspaceDownload(state, expected, async (offset) => {
        reads++
        return part(offset)
      }, async () => writes++, signal), { message: 'workspace_files.download_size_changed' })
    }
    assert.equal(reads, 1)
    assert.equal(writes, 0)
  }
})
