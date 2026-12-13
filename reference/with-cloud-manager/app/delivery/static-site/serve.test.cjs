'use strict'

const assert = require('node:assert/strict')
const { cpSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } = require('node:fs')
const { request } = require('node:http')
const { tmpdir } = require('node:os')
const { join } = require('node:path')
const { test } = require('node:test')

test('serves assets and readiness without disclosing directories or files outside the site', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'plumego-static-site-'))
  mkdirSync(join(root, 'www', 'downloads'), { recursive: true })
  mkdirSync(join(root, 'www', 'pages'))
  const entry = join(root, 'serve.cjs')
  cpSync(join(__dirname, 'serve.cjs'), entry)
  writeFileSync(join(root, 'private.txt'), 'outside web root')
  writeFileSync(join(root, 'www', 'index.html'), '<h1>Home</h1>')
  writeFileSync(join(root, 'www', 'pages', 'index.htm'), '<h1>Page</h1>')
  writeFileSync(join(root, 'www', 'downloads', 'style.css'), 'h1{color:red}')
  const server = require(entry).siteServer()
  t.after(async () => {
    await new Promise((resolve) => server.close(resolve))
    rmSync(root, { recursive: true, force: true })
  })
  await new Promise((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  function get(path, method = 'GET', headers) {
    return new Promise((resolve, reject) => {
      const req = request({ host: '127.0.0.1', port: server.address().port, path, method, headers }, (response) => {
        let body = ''
        response.setEncoding('utf8')
        response.on('data', (chunk) => { body += chunk })
        response.on('end', () => resolve({ status: response.statusCode, headers: response.headers, body }))
        response.on('error', reject)
      })
      req.on('error', reject)
      req.end()
    })
  }

  assert.equal((await get('/readyz')).status, 204)
  assert.equal((await get('/')).body, '<h1>Home</h1>')
  assert.equal((await get('/pages/')).body, '<h1>Page</h1>')
  const redirect = await get('/pages?from=menu')
  assert.equal(redirect.status, 301)
  assert.equal(redirect.headers.location, '/pages/?from=menu')
  const asset = await get('/downloads/style.css')
  assert.match(asset.headers['content-type'], /^text\/css/)
  assert.equal(asset.body, 'h1{color:red}')
  const head = await get('/downloads/style.css', 'HEAD')
  assert.equal(head.status, 200)
  assert.equal(head.headers['content-length'], asset.headers['content-length'])
  assert.equal(head.body, '')
  assert.equal((await get('/downloads/style.css', 'GET', { 'If-Modified-Since': asset.headers['last-modified'] })).status, 304)
  assert.equal((await get('/downloads/')).status, 404)
  assert.equal((await get('/%2e%2e/private.txt')).status, 404)
  assert.equal((await get('/%')).status, 400)
})
