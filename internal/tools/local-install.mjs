import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { validateVersion } from './release-plan.mjs'

const cwd = fileURLToPath(new URL('../../', import.meta.url))
const run = (name, ...args) => execFileSync(name, args, { cwd, encoding: 'utf8' }).trim()
const modulePath = 'github.com/birdordev/plumego/cmd/plumego'
const version = process.argv[2]
validateVersion(version)
assert.ok(/^v[01]\./.test(version), 'The CLI module has no major version suffix')
assert.equal(run('git', 'status', '--porcelain', '--', 'cmd/plumego'), '', 'Commit CLI changes before rehearsing installation')
const revision = run('git', 'rev-parse', 'HEAD')
const mod = run('git', 'show', revision + ':cmd/plumego/go.mod')
assert.equal(mod.split('\n')[0], 'module ' + modulePath)
const cache = join(run('go', 'env', 'GOMODCACHE'), 'cache/download')
const proxy = mkdtempSync(join(tmpdir(), 'plumego-proxy-'))
try {
  const dir = join(proxy, modulePath, '@v')
  mkdirSync(dir, { recursive: true })
  const time = run('git', 'show', '-s', '--format=%cI', revision)
  writeFileSync(join(dir, 'list'), version + '\n')
  writeFileSync(join(dir, version + '.info'), JSON.stringify({ Version: version, Time: time }))
  writeFileSync(join(dir, version + '.mod'), mod + '\n')
  run('git', 'archive', '--format=zip', '--prefix=' + modulePath + '@' + version + '/',
    '--output=' + join(dir, version + '.zip'), revision + ':cmd/plumego')
  // Restrict dependency resolution to local files for this subprocess only.
  const env = {
    ...process.env, GOENV: 'off', GOTOOLCHAIN: 'local', GONOPROXY: 'none',
    GOPROXY: [proxy, cache].map(path => pathToFileURL(path).href).join(','),
    GOSUMDB: 'off', GOVCS: '*:off',
  }
  console.log(JSON.stringify({ mode: 'local-only', revision, version }))
  for (const query of [version, 'latest']) {
    console.log('Installing ' + modulePath + '@' + query)
    execFileSync(process.execPath, ['internal/tools/application-smoke.mjs', query, version],
      { cwd, env, stdio: 'inherit' })
  }
} finally {
  rmSync(proxy, { recursive: true, force: true })
}
