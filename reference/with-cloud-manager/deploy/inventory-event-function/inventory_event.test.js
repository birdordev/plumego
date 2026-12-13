'use strict'

const assert = require('node:assert/strict')
const { EventEmitter } = require('node:events')
const https = require('node:https')
const { test } = require('node:test')
const { handler, relayRequest } = require('./inventory_event')

const configuration = {
  CLOUD_MANAGER_INVENTORY_EVENT_URL: 'https://manager.test/v1/inventory-events/native',
  CLOUD_MANAGER_API_TOKEN: 'x'.repeat(32),
  CLOUD_MANAGER_INVENTORY_EVENT_REMOTE_IDENTITY: 'account',
  CLOUD_MANAGER_INVENTORY_EVENT_REGION: 'region',
}

test('forms a scoped HTTPS request and preserves raw event integers', () => {
  const event = Buffer.from('{"detail":{"account":9223372036854775807},"source":"ecs"}')
  const request = relayRequest(event, configuration)
  assert.equal(request.options.method, 'POST')
  assert.equal(request.url.href, configuration.CLOUD_MANAGER_INVENTORY_EVENT_URL)
  assert.equal(request.options.headers.Authorization, 'Bearer ' + configuration.CLOUD_MANAGER_API_TOKEN)
  assert.equal(request.options.headers['Content-Length'], request.body.length)
  assert.match(request.body.toString(), /"remote_identity":"account","region":"region"/)
  assert.match(request.body.toString(), /9223372036854775807/)
})

test('rejects duplicate fields, non-object events, nonfinite numbers and oversized bodies', () => {
  for (const event of ['{"nested":[{"field":1,"\\u0066ield":2}]}', '{"field":1e400}', Buffer.from([255]), []]) {
    assert.throws(() => relayRequest(event, configuration), /invalid inventory event JSON|expected one inventory event object/)
  }
  assert.throws(() => relayRequest({ content: 'x'.repeat(128 * 1024) }, configuration), /size limit/)
})

test('rejects insecure destinations, embedded credentials and invalid service tokens', () => {
  for (const target of [
    'http://manager.test/inventory-events/native',
    'https://@manager.test/inventory-events/native',
    'https://manager.test/inventory-events/native?other=1',
    'https://manager.test/wrong',
  ]) {
    const env = { ...configuration, CLOUD_MANAGER_INVENTORY_EVENT_URL: target }
    assert.throws(() => relayRequest({}, env), /invalid inventory event relay configuration/)
  }
  assert.throws(() => relayRequest({}, { ...configuration, CLOUD_MANAGER_API_TOKEN: 'too short' }), /invalid inventory event relay configuration/)
})

test('only accepts 202 and sends no follow-up request on a redirect', async (t) => {
  const previous = new Map(Object.keys(configuration).map((key) => [key, process.env[key]]))
  Object.assign(process.env, configuration)
  t.after(() => {
    for (const [key, value] of previous) {
      if (value === undefined) delete process.env[key]
      else process.env[key] = value
    }
  })
  let status = 202
  const transport = t.mock.method(https, 'request', (_url, _options, callback) => {
    const request = new EventEmitter()
    request.end = () => queueMicrotask(() => {
      callback({ statusCode: status, destroy() {} })
      request.emit('close')
    })
    return request
  })
  assert.deepEqual(await handler({ source: 'ecs' }), { accepted: true })
  status = 302
  await assert.rejects(handler({ source: 'ecs' }), /HTTP 302/)
  assert.equal(transport.mock.callCount(), 2)
})
