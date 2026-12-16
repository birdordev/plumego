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

const cache = await mkdtemp(join(tmpdir(), 'plumego-recovery-report-test.'))
let collectRecoveryReport
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    ;({ collectRecoveryReport } = await server.ssrLoadModule('/src/features/local-runtime/recovery-ledger/export.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cache, { recursive: true, force: true })
}

const scope = { tenant: 'lab', project: 'demo' }
const base = '/v1/tenants/lab/projects/demo'
const timestamp = '2026-12-15T12:00:00Z'
const maxRPO = '9223372036854775807'
const item = (id, connector = 'rack') => ({
  id, connector, target: 'isolated-target', kind: 'site-pvc-recovery', status: 'succeeded', created_at: timestamp,
  budget: { max_rpo_ms: maxRPO, max_rto_ms: '90' },
  measurement: { observed_rpo_ms: maxRPO, observed_rto_ms: '120', read_back_at: timestamp, objectives_met: false },
})
const envelope = (items, next) => Response.json({ data: { items, next } })

test('exports all filtered pages from the beginning and preserves exact millisecond evidence', async (t) => {
  const calls = []
  const timeline = { recovery_point_at: '2026-12-15T11:59:59.000001Z', failure_at: '2026-12-15T11:59:59.5Z' }
  t.mock.method(globalThis, 'fetch', async (path, init) => {
    assert.equal(init.method, 'GET')
    calls.push(path)
    return calls.length === 1 ? envelope([{ ...item('restore'), timeline }], 'page-2') : envelope([item('restore', 'other-rack')])
  })
  const filters = 'kind=site-pvc-recovery&target=isolated-target&outcome=missed_rto&from=2026-12-01&through=2026-12-15'
  const report = await collectRecoveryReport(base, scope, filters + '&after=ignored', new AbortController().signal)
  assert.deepEqual(calls, [
    base + '/recovery-operations?' + filters,
    base + '/recovery-operations?' + filters + '&after=page-2',
  ])
  assert.deepEqual(report.filters, { kind: 'site-pvc-recovery', target: 'isolated-target', outcome: 'missed_rto', from: '2026-12-01', through: '2026-12-15' })
  assert.equal(report.items[0].breach, 'missed_rto')
  assert.equal(report.tenant, scope.tenant)
  assert.equal(report.project, scope.project)
  assert.deepEqual(report.items[0].timeline, timeline)
  assert.equal(report.items[1].timeline, undefined)
  assert.ok(report.started_at <= report.finished_at)
  assert.deepEqual(report.items.map((entry) => [entry.connector, entry.id, entry.outcome, entry.measurement.observed_rpo_ms]), [
    ['rack', 'restore', 'missed', maxRPO], ['other-rack', 'restore', 'missed', maxRPO],
  ])
})

test('rejects duplicate rows and repeated cursors', async (t) => {
  for (const duplicate of ['row', 'cursor']) {
    let calls = 0
    const mocked = t.mock.method(globalThis, 'fetch', async () => {
      calls++
      if (calls === 1 || duplicate === 'row') return envelope([item('first')], 'cursor-1')
      return envelope([item('second')], 'cursor-1')
    })
    await assert.rejects(collectRecoveryReport(base, scope, '', new AbortController().signal))
    assert.equal(calls, 2)
    mocked.mock.restore()
  }
})

test('stops on cancellation and surfaces a denied later page', async (t) => {
  const controller = new AbortController()
  const cancelled = t.mock.method(globalThis, 'fetch', async () => {
    controller.abort()
    return envelope([item('first')], 'more')
  })
  await assert.rejects(collectRecoveryReport(base, scope, '', controller.signal), { name: 'AbortError' })
  assert.equal(cancelled.mock.callCount(), 1)
  cancelled.mock.restore()
  let calls = 0
  t.mock.method(globalThis, 'fetch', async () =>
    ++calls === 1 ? envelope([item('first')], 'more') : new Response(null, { status: 403 }))
  await assert.rejects(collectRecoveryReport(base, scope, '', new AbortController().signal), { status: 403 })
})

test('allows exactly 2,000 records and rejects a continuation beyond the limit', async (t) => {
  for (const hasMoreAtLimit of [false, true]) {
    let calls = 0
    const mocked = t.mock.method(globalThis, 'fetch', async () => {
      const page = ++calls
      return envelope(Array.from({ length: 50 }, (_, row) => item('restore-' + page + '-' + row)),
        page < 40 || hasMoreAtLimit ? 'page-' + (page + 1) : undefined)
    })
    const report = collectRecoveryReport(base, scope, '', new AbortController().signal)
    if (hasMoreAtLimit) await assert.rejects(report)
    else assert.equal((await report).items.length, 2000)
    assert.equal(calls, 40)
    mocked.mock.restore()
  }
})

test('distinguishes one millisecond above a large RPO budget and simultaneous breaches', async (t) => {
  const rows = ['rpo', 'both', 'met'].map((id) => {
    const row = item(id)
    if (id !== 'met') row.budget.max_rpo_ms = '9223372036854775806'
    if (id !== 'both') row.measurement.observed_rto_ms = '90'
    row.measurement.objectives_met = id === 'met'
    return row
  })
  t.mock.method(globalThis, 'fetch', async () => envelope(rows))
  const report = await collectRecoveryReport(base, scope, '', new AbortController().signal)
  assert.deepEqual(report.items.map((row) => row.breach), ['missed_rpo', 'missed_both', undefined])
})

test('导出待对账写入时保留原始结果，不生成实测数据', async (t) => {
  const filters = 'outcome=reconciliation'
  const row = { ...item('expired'), status: 'claimed', measurement: undefined, reconciliation: true }
  t.mock.method(globalThis, 'fetch', async (path) => {
    assert.equal(path, base + '/recovery-operations?' + filters)
    return envelope([row, { ...row, id: 'legacy', status: 'uncertain', budget: undefined }])
  })
  const report = await collectRecoveryReport(base, scope, filters, new AbortController().signal)
  assert.deepEqual(report.items.map((entry) => entry.outcome), ['pending', 'unbudgeted'])
  for (const entry of report.items) {
    assert.equal(entry.reconciliation, true)
    assert.equal(entry.measurement, undefined)
  }
})

test('逾期等待保留判断时刻与对账标记，不生成实测超限结论', async (t) => {
  const record = { ...item('late'), status: 'uncertain', measurement: undefined, reconciliation: true,
    timeline: { failure_at: timestamp }, rto_deadline_at: '2026-12-15T12:00:00.090Z', overdue_as_of: '2026-12-15T12:00:00.090001Z' }
  t.mock.method(globalThis, 'fetch', async (path) => {
    assert.equal(path, base + '/recovery-operations?outcome=overdue')
    return envelope([record])
  })
  const report = await collectRecoveryReport(base, scope, 'outcome=overdue', new AbortController().signal)
  const [entry] = report.items
  assert.equal(entry.outcome, 'pending')
  assert.equal(entry.breach, undefined)
  assert.equal(entry.reconciliation, true)
  assert.equal(entry.rto_deadline_at, record.rto_deadline_at)
  assert.equal(entry.overdue_as_of, record.overdue_as_of)
})

test('隔离恢复回执等待与实测 RTO 分开导出', async (t) => {
  const record = { ...item('waiting'), kind: 'site-project-data-restore', status: 'claimed',
    measurement: undefined, write_authorized_at: timestamp, wait_deadline_at: '2026-12-15T12:00:00.090Z',
    overdue_as_of: '2026-12-15T12:00:00.090001Z' }
  t.mock.method(globalThis, 'fetch', async () => envelope([record]))
  const report = await collectRecoveryReport(base, scope, 'outcome=overdue', new AbortController().signal)
  const [entry] = report.items
  assert.equal(entry.outcome, 'pending')
  assert.equal(entry.write_authorized_at, timestamp)
  assert.equal(entry.wait_deadline_at, record.wait_deadline_at)
  assert.equal(entry.rto_deadline_at, undefined)
  assert.equal(entry.breach, undefined)
})
