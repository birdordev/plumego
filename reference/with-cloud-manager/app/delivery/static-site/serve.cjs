'use strict'

const { createReadStream } = require('node:fs')
const { stat } = require('node:fs/promises')
const { createServer } = require('node:http')
const { extname, join } = require('node:path')
const { pipeline } = require('node:stream')

const root = join(__dirname, 'www')
const contentTypes = new Map(Object.entries({
  '.html': 'text/html; charset=utf-8', '.htm': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8', '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8', '.json': 'application/json',
  '.map': 'application/json', '.txt': 'text/plain; charset=utf-8',
  '.csv': 'text/csv; charset=utf-8', '.md': 'text/markdown; charset=utf-8',
  '.webmanifest': 'application/manifest+json',
  '.xml': 'application/xml', '.svg': 'image/svg+xml', '.png': 'image/png',
  '.jpg': 'image/jpeg', '.jpeg': 'image/jpeg', '.gif': 'image/gif',
  '.webp': 'image/webp', '.ico': 'image/x-icon', '.avif': 'image/avif',
  '.woff': 'font/woff', '.woff2': 'font/woff2', '.ttf': 'font/ttf', '.otf': 'font/otf',
  '.wasm': 'application/wasm', '.pdf': 'application/pdf', '.mp4': 'video/mp4',
  '.webm': 'video/webm', '.mp3': 'audio/mpeg', '.gz': 'application/gzip',
}))

async function serve(request, response) {
  if (!['GET', 'HEAD'].includes(request.method)) {
    response.writeHead(501).end()
    return
  }
  if (request.url === '/readyz') {
    response.writeHead(204).end()
    return
  }

  const path = request.url.split(/[?#]/, 1)[0]
  let segments
  try {
    segments = decodeURIComponent(path).split('/').filter(Boolean)
  } catch {
    response.writeHead(400).end()
    return
  }
  if (!path.startsWith('/') || path.startsWith('//') ||
      segments.some((part) => part.startsWith('.') || /[\\\x00-\x1f\x7f]/.test(part))) {
    response.writeHead(404).end()
    return
  }
  let target = join(root, ...segments)
  let info = await stat(target)
  if (info.isDirectory()) {
    if (!path.endsWith('/')) {
      response.writeHead(301, { Location: path + '/' + request.url.slice(path.length), 'Content-Length': 0 }).end()
      return
    }
    for (const index of ['index.html', 'index.htm']) {
      const candidate = join(target, index)
      const found = await stat(candidate).catch(() => null)
      if (found?.isFile()) {
        target = candidate
        info = found
        break
      }
    }
  }
  if (!info.isFile()) {
    response.writeHead(404).end()
    return
  }

  const modified = Math.floor(info.mtimeMs / 1000) * 1000
  const lastModified = new Date(modified).toUTCString()
  const since = Date.parse(request.headers['if-modified-since'])
  if (request.headers['if-none-match'] === undefined && since >= modified) {
    response.writeHead(304).end()
    return
  }
  response.writeHead(200, {
    'Content-Type': contentTypes.get(extname(target).toLowerCase()) ?? 'application/octet-stream',
    'Content-Length': info.size,
    'Last-Modified': lastModified,
  })
  if (request.method === 'HEAD') response.end()
  else pipeline(createReadStream(target), response, () => {})
}

function siteServer() {
  return createServer((request, response) => {
    serve(request, response).catch((error) => {
      if (response.headersSent) response.destroy()
      else response.writeHead(error.code === 'ENOENT' || error.code === 'ENOTDIR' ? 404 : 500).end()
    })
  })
}

if (require.main === module) siteServer().listen(8080, '0.0.0.0')

module.exports = { siteServer }
