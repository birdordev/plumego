import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setImmediate } from 'node:timers/promises'
import { after, test } from 'node:test'
import { createServer } from 'vite'

const cache = await mkdtemp(join(tmpdir(), 'plumego-operation-console-test.'))
let followOperationEvents
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, watch: null } })
  try {
    ({ followOperationEvents } = await server.ssrLoadModule('/src/features/operations/detail/events/stream.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}

const origin = 'https://console.example.test'
Object.defineProperty(globalThis, 'location', { value: { origin }, configurable: true })
after(() => { delete globalThis.location })

const initial = '9007199254740992'
const first = '9007199254740993'
const last = '9007199254740994'
const firstFingerprint = 'a'.repeat(64)
const lastFingerprint = 'b'.repeat(64)

const frame = (id, status, cursor_fingerprint) => `id: ${id}\r\nevent: operation\r\ndata: ${JSON.stringify({
  sequence: id, status, cursor_fingerprint, recorded_at: '2026-11-30T00:00:00Z',
})}\r\n\r\n`

function stream(chunks, headers = {}) {
  const encoder = new TextEncoder()
  return new Response(new ReadableStream({ start(controller) {
    for (const chunk of chunks) controller.enqueue(encoder.encode(chunk))
    controller.close()
  } }), { headers: { 'Content-Type': 'text/event-stream; charset=utf-8', ...headers } })
}

function follow(signal, states = [], events = [], fingerprint) {
  return followOperationEvents({ target: '/v1/operations/op', after: initial, fingerprint, signal,
    onState: (state) => states.push(state), onEvent: (event) => events.push(event.sequence) })
}

async function until(condition) {
  for (let poll = 0; poll < 20 && !condition(); poll++) await setImmediate()
  assert.ok(condition())
}

test('operation stream resumes a partial frame through 429 and 503 without losing the exact cursor', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const complete = frame(first, 'queued', firstFingerprint)
  const terminal = frame(last, 'succeeded', lastFingerprint)
  const replies = [stream([complete.slice(0, -1), complete.slice(-1) + terminal.slice(0, -4)]),
    new Response(null, { status: 429, headers: { 'Retry-After': '4' } }), new Response(null, { status: 503 }),
    stream([complete, terminal], { 'Operation-Event-Cursor-Verified': 'true' })]
  const requested = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    assert.equal(url.origin, origin)
    assert.equal(url.searchParams.get('after'), initial)
    assert.equal(options.credentials, 'same-origin')
    assert.equal(options.redirect, 'error')
    requested.push([options.headers.get('Last-Event-ID'), options.headers.get('Operation-Event-Cursor-Fingerprint')])
    return replies.shift()
  })
  const states = [], events = []
  const result = follow(new AbortController().signal, states, events)
  const retries = () => states.filter((state) => state === 'retrying').length
  await until(() => retries() === 1)
  t.mock.timers.tick(2000)
  await until(() => retries() === 2)
  assert.deepEqual(events, [first])
  t.mock.timers.tick(3999)
  await setImmediate()
  assert.equal(requested.length, 2)
  t.mock.timers.tick(1)
  await until(() => retries() === 3)
  t.mock.timers.tick(2000)
  assert.equal(await result, 'finished')
  assert.deepEqual(requested, [[null, null], [first, firstFingerprint], [first, firstFingerprint], [first, firstFingerprint]])
  assert.deepEqual(events, [first, last])
})

test('operation stream stops on denied authorization, revoked access or malformed frames', async (t) => {
  const cases = [new Response(null, { status: 401 }), new Response(null, { status: 403 }),
    stream(['event: access-revoked\ndata: {}\n\n', frame(last, 'succeeded')]),
    stream(['data: ' + 'x'.repeat(8192)]), stream([frame(last, 'succeeded').replace(`id: ${last}`, `id: ${first}`)])]
  const fetch = t.mock.method(globalThis, 'fetch', async () => cases.shift())
  const events = []
  for (const expected of ['access-revoked', 'access-revoked', 'access-revoked', 'invalid', 'invalid']) {
    assert.equal(await follow(new AbortController().signal, [], events), expected)
  }
  assert.equal(fetch.mock.callCount(), 5)
  assert.deepEqual(events, [])
})

test('aborting operation tracking clears a pending retry', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response(null, { status: 503 }))
  const controller = new AbortController()
  const states = []
  const result = follow(controller.signal, states)
  await until(() => states.includes('retrying'))
  controller.abort()
  assert.equal(await result, 'stopped')
  t.mock.timers.tick(60_000)
  assert.equal(fetch.mock.callCount(), 1)
})

test('operation stream stops without replaying a terminal event already at the cursor', async (t) => {
  const statuses = ['succeeded', 'failed', 'queued', '']
  const fetch = t.mock.method(globalThis, 'fetch', async (_url, options) => {
    assert.equal(options.headers.get('Prefer'), 'operation-terminal-status')
    return new Response(null, { status: 204, headers: { 'Operation-Status': statuses.shift() } })
  })
  const states = [], events = []
  for (const expected of ['finished', 'finished', 'invalid', 'invalid']) {
    assert.equal(await follow(new AbortController().signal, states, events), expected)
  }
  assert.equal(fetch.mock.callCount(), 4)
  assert.deepEqual(events, [])
  assert.deepEqual(states, [])
})

test('an ahead-of-history cursor stops streaming without resetting the request', async (t) => {
  const latest = ['9007199254740991', initial, '0', null]
  const fetch = t.mock.method(globalThis, 'fetch', async (url) => {
    assert.equal(url.searchParams.get('after'), initial)
    const value = latest.shift()
    return new Response(null, { status: 409, headers: value === null ? {} : { 'Operation-Event-Last-Sequence': value } })
  })
  const states = [], events = []
  for (const expected of ['cursor-ahead', 'invalid', 'cursor-ahead', 'unavailable']) {
    assert.equal(await follow(new AbortController().signal, states, events), expected)
  }
  assert.equal(fetch.mock.callCount(), 4)
  assert.deepEqual(states, [])
  assert.deepEqual(events, [])
})

test('an anchored cursor stops on divergent history or a successful response without verification', async (t) => {
  const conflict = new Response(null, { status: 409, headers: {
    'Operation-Event-Last-Sequence': last, 'Operation-Event-Cursor-Conflict': 'diverged',
  } })
  const unverified = new Response(null, { status: 204, headers: { 'Operation-Status': 'succeeded' } })
  const incorrectReplay = stream([frame(initial, 'queued', lastFingerprint)], { 'Operation-Event-Cursor-Verified': 'true' })
  const replies = [conflict, unverified, incorrectReplay]
  const fetch = t.mock.method(globalThis, 'fetch', async (_url, options) => {
    assert.equal(options.headers.get('Operation-Event-Cursor-Fingerprint'), firstFingerprint)
    return replies.shift()
  })
  const events = []
  for (const expected of ['cursor-diverged', 'invalid', 'invalid']) {
    assert.equal(await follow(new AbortController().signal, [], events, firstFingerprint), expected)
  }
  assert.equal(fetch.mock.callCount(), 3)
  assert.deepEqual(events, [])
})
