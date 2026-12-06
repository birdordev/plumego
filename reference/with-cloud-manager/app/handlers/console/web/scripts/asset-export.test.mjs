import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { createServer } from 'vite'

const origin = 'https://console.example.test'
const location = new URL('/console?lang=en', origin)
Object.defineProperty(globalThis, 'location', { value: location, configurable: true })
Object.defineProperty(globalThis, 'window', { value: { location }, configurable: true })
after(() => { delete globalThis.location; delete globalThis.window })

const cache = await mkdtemp(join(tmpdir(), 'plumego-export-console-test.'))
let assetCSVQuery, saveLargeAssetCSV
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    ({ assetCSVQuery, saveLargeAssetCSV } = await server.ssrLoadModule('/src/features/assets/inventory/export/api.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}

test('requests optional hardware export columns for bare-metal assets', () => {
  const params = new URLSearchParams(assetCSVQuery('kind=bare-metal&account=rack'))
  assert.equal(params.get('include_storage'), 'true')
  assert.equal(params.get('include_processors'), 'true')
  assert.equal(params.get('include_memory'), 'true')
  assert.equal(params.get('include_network'), 'true')
  assert.equal(params.get('include_firmware'), 'true')
  assert.equal(params.get('include_chassis_health'), 'true')
  assert.equal(params.get('include_chassis_temperature'), 'true')
  assert.equal(params.get('account'), 'rack')
  assert.equal(assetCSVQuery('kind=instance'), '?kind=instance')
})

const path = '/v1/tenants/lab/projects/demo/assets/export-large?kind=instance'
const csvType = { 'Content-Type': 'text/csv; charset=utf-8' }
const first = 'id,name\n'
const last = 'one,云\n'
const size = new TextEncoder().encode(first + last).byteLength

function csvResponse(chunks, length = size, extra = {}) {
  return new Response(new ReadableStream({ start(controller) {
    for (const chunk of chunks) controller.enqueue(new TextEncoder().encode(chunk))
    controller.close()
  } }), { headers: { ...csvType, 'Content-Length': String(length), ...extra } })
}

function saveTarget({ write } = {}) {
  const result = { opens: 0, commits: 0, aborts: 0, content: '' }
  return {
    result,
    handle: { async createWritable() {
      result.opens++
      return new WritableStream({
        write(chunk) { result.content += new TextDecoder().decode(chunk); return write?.() },
        close() { result.commits++ },
        abort() { result.aborts++ },
      })
    } },
  }
}

test('streams authenticated CSV in bytes and closes the file only upon a complete body', async (t) => {
  const signal = new AbortController().signal
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(url, path)
    assert.equal(options.credentials, 'same-origin')
    assert.equal(options.redirect, 'error')
    assert.equal(options.headers.get('Accept'), 'text/csv')
    assert.equal(options.signal, signal)
    const response = csvResponse([first, last])
    response.blob = () => assert.fail('bulk export must not request an in-memory Blob')
    return response
  })
  const { handle, result } = saveTarget()
  const progress = []
  await saveLargeAssetCSV(path, handle, signal, (ratio) => progress.push(ratio))
  assert.deepEqual(result, { opens: 1, commits: 1, aborts: 0, content: first + last })
  assert.equal(progress[0], 0)
  assert.ok(progress[1] > 0 && progress[1] < 1)
  assert.equal(progress.at(-1), 1)
})

test('rejects interrupted, oversized and encoded exports without committing a file', async (t) => {
  const responses = [csvResponse([first]), csvResponse([first, last], 2),
    csvResponse([first, last], size, { 'Content-Encoding': 'gzip' }), new Response(null, { status: 403 })]
  t.mock.method(globalThis, 'fetch', async () => responses.shift())
  for (const opens of [1, 1, 0, 0]) {
    const { handle, result } = saveTarget()
    await assert.rejects(saveLargeAssetCSV(path, handle, new AbortController().signal, () => {}))
    assert.equal(result.opens, opens)
    assert.equal(result.commits, 0)
    assert.equal(result.aborts, opens)
  }
})

test('cancelling a live download aborts the writable target before the CSV is published', async (t) => {
  const controller = new AbortController()
  const response = new Response(new ReadableStream({ start(source) {
    source.enqueue(new TextEncoder().encode(first))
  } }), { headers: { ...csvType, 'Content-Length': String(size) } })
  t.mock.method(globalThis, 'fetch', async () => response)
  const { handle, result } = saveTarget({ write: () => controller.abort() })
  await assert.rejects(saveLargeAssetCSV(path, handle, controller.signal, () => {}), { name: 'AbortError' })
  assert.deepEqual(result, { opens: 1, commits: 0, aborts: 1, content: first })
})
