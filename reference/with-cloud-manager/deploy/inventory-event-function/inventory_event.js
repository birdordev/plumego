'use strict'

const https = require('node:https')
const { TextDecoder } = require('node:util')
const sizeLimit = 128 * 1024

function rejectDuplicateKeys(text) {
  const scopes = []
  const tokens = /("(?:[^"\\]|\\.)*")(?=\s*:)|"(?:[^"\\]|\\.)*"|[[\]{}]/gs
  for (const [token, field] of text.matchAll(tokens)) {
    if (token === '{') scopes.push(new Set())
    else if (token === '[') scopes.push(null)
    else if (token === '}' || token === ']') scopes.pop()
    else if (field !== undefined) {
      const key = JSON.parse(field)
      const scope = scopes.at(-1)
      if (scope.has(key)) throw new Error('duplicate event field')
      scope.add(key)
    }
  }
}

function eventJSON(event) {
  const raw = Buffer.isBuffer(event) || typeof event === 'string'
  if (raw && Buffer.byteLength(event) > sizeLimit) throw new Error('inventory event exceeds the size limit')
  let text
  try {
    const finite = (_key, value) => {
      if (typeof value === 'number' && !Number.isFinite(value)) throw new Error('invalid number')
      return value
    }
    if (raw) {
      text = Buffer.isBuffer(event) ? new TextDecoder('utf-8', { fatal: true }).decode(event) : event
      event = JSON.parse(text, finite)
      rejectDuplicateKeys(text)
    } else {
      text = JSON.stringify(event, finite)
    }
  } catch {
    throw new Error('invalid inventory event JSON')
  }
  if (event === null || typeof event !== 'object' || Array.isArray(event) || !text?.trimStart().startsWith('{')) {
    throw new Error('expected one inventory event object')
  }
  return text
}

function relayRequest(event, environment) {
  const target = environment.CLOUD_MANAGER_INVENTORY_EVENT_URL
  const token = environment.CLOUD_MANAGER_API_TOKEN
  const remoteIdentity = environment.CLOUD_MANAGER_INVENTORY_EVENT_REMOTE_IDENTITY
  const region = environment.CLOUD_MANAGER_INVENTORY_EVENT_REGION
  const invalid = () => new Error('invalid inventory event relay configuration')
  if (!target || !/^https:\/\//i.test(target) || /[\s\x00-\x1f\\?#]/.test(target) ||
      !/^[!-~]{32,512}$/.test(token ?? '') || !remoteIdentity || !region) throw invalid()

  let url
  try {
    url = new URL(target)
  } catch {
    throw invalid()
  }
  if (url.username || url.password || !url.pathname.endsWith('/inventory-events/native') ||
      /^https:\/\/[^/]*@/i.test(target)) throw invalid()

  const metadata = JSON.stringify({ remote_identity: remoteIdentity, region })
  const body = Buffer.from(metadata.slice(0, -1) + ',"event":' + eventJSON(event) + '}')
  if (body.length > sizeLimit) throw new Error('inventory event exceeds the size limit')
  return {
    url,
    options: {
      method: 'POST',
      headers: {
        Authorization: 'Bearer ' + token,
        'Content-Type': 'application/json',
        'Content-Length': body.length,
      },
    },
    body,
  }
}

function deliver({ url, options, body }) {
  return new Promise((resolve, reject) => {
    const unavailable = () => new Error('inventory event delivery unavailable')
    const request = https.request(url, options, (response) => {
      response.destroy()
      if (response.statusCode === 202) resolve({ accepted: true })
      else reject(new Error('inventory event delivery failed (HTTP ' + response.statusCode + ')'))
    })
    const timeout = setTimeout(() => request.destroy(unavailable()), 6_000)
    request.once('close', () => clearTimeout(timeout))
    request.once('error', () => reject(unavailable()))
    request.end(body)
  })
}

async function handler(event) {
  return deliver(relayRequest(event, process.env))
}

module.exports = { handler, relayRequest }
