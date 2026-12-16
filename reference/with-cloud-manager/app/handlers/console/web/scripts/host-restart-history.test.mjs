import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { createServer } from 'vite'

const cacheDir = await mkdtemp(join(tmpdir(), 'plumego-host-restart-history-test.'))
let navigation
let filterQuery
try {
  const server = await createServer({ appType: 'custom', cacheDir, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    navigation = await server.ssrLoadModule('/src/shared/navigation/host-restart-history.ts')
    ;({ filterQuery } = await server.ssrLoadModule('/src/app/workspace/workspace-filters.ts'))
  } finally {
    await server.close()
  }
} finally {
  await rm(cacheDir, { recursive: true, force: true })
}

const { hostRestartHistoryQuery, readHostRestartFocus } = navigation

test('keeps the original slash-delimited host identity and service in the anchored link', () => {
  const query = new URLSearchParams(hostRestartHistoryQuery(
    'rack-1/linux/old/server/service_restart_increase', 'worker@api.service', '2026-12-15T14:00:00+08:00',
  ))
  assert.equal(query.get('connector'), 'rack-1')
  const prefixed = new URLSearchParams()
  for (const [key, value] of query) prefixed.set('filter.' + key, value)
  const restored = new URLSearchParams(filterQuery('local-runtime', prefixed, 'filter.'))
  assert.equal(restored.get('connector'), 'rack-1')
  assert.deepEqual(readHostRestartFocus(restored), {
    resource: 'linux/old/server', service: 'worker@api.service', until: '2026-12-15T06:16:00.000Z',
  })
})

test('ignores ambiguous parameters and invalid unit, host or timestamp values', () => {
  const subject = 'rack-1/linux/old/service_restart_increase'
  assert.equal(hostRestartHistoryQuery('rack-1/linux/old/network_errors_ps', 'worker.service', '2026-12-15T14:00:00Z'), undefined)
  assert.equal(hostRestartHistoryQuery(subject, '../worker.service', '2026-12-15T14:00:00Z'), undefined)
  assert.equal(hostRestartHistoryQuery(subject, 'worker.service', '2026-12-15T14:00:01Z'), undefined)
  const query = new URLSearchParams(hostRestartHistoryQuery(subject, 'worker.service', '2026-12-15T14:00:00Z'))
  query.append('restart_host', 'substitute')
  assert.equal(readHostRestartFocus(query), undefined)
})
