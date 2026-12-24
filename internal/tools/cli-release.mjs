import { validateVersion } from './release-plan.mjs'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const [, , version, output] = process.argv
validateVersion(version)
assert.ok(output, 'Specify a new output directory')
const dir = resolve(output)
const cwd = fileURLToPath(new URL('../../cmd/plumego/', import.meta.url))
const env = { ...process.env, GOWORK: 'off', CGO_ENABLED: '0' }
const run = (cmd, ...args) => execFileSync(cmd, args, { cwd, env, encoding: 'utf8' }).trim()
const commit = run('git', 'rev-parse', 'HEAD')
const date = run('git', 'show', '-s', '--format=%cI', commit)
const dirty = run('git', 'status', '--porcelain', '--untracked-files=normal') !== ''
if (process.env.GITHUB_ACTIONS === 'true') {
  assert.ok(!dirty, 'Release builds require a clean working tree')
  assert.equal(process.env.GITHUB_SHA, commit, 'Checked-out commit does not match the release event')
  assert.ok(['v', 'cmd/plumego/v'].some(prefix => process.env.GITHUB_REF === 'refs/tags/' + prefix + version.slice(1)), 'Tag does not match the build version')
}
const revision = commit + (dirty ? '-dirty' : '')
const pin = readFileSync(join(cwd, 'go.mod'), 'utf8').match(/^\s*github\.com\/birdordev\/plumego (v\S+)$/m)?.[1]
assert.ok(pin, 'Missing pinned framework version')
assert.ok(readFileSync(join(cwd, 'internal/scaffold/scaffold.go'), 'utf8').includes('const ReleaseVersion = "' + pin + '"'), 'Scaffold and CLI framework versions differ')
const flags = ['-s -w', '-X main.version=' + version, '-X main.gitCommit=' + revision, '-X main.buildDate=' + date]
const [host, arch] = run('go', 'env', 'GOHOSTOS', 'GOHOSTARCH').split(/\s+/)
const checksums = []
mkdirSync(dir)
for (const os of ['linux', 'darwin', 'windows']) {
  for (const cpu of ['amd64', 'arm64']) {
    const name = 'plumego-' + os + '-' + cpu + (os === 'windows' ? '.exe' : '')
    const file = join(dir, name)
    console.log(name)
    execFileSync('go', ['build', '-mod=readonly', '-trimpath', '-ldflags', flags.join(' '), '-o', file, '.'],
      { cwd, stdio: 'inherit', env: { ...env, GOOS: os, GOARCH: cpu } })
    const meta = run('go', 'version', '-m', file)
    assert.ok(meta.includes('GOOS=' + os) && meta.includes('GOARCH=' + cpu))
    if (host === os && arch === cpu) {
      const info = JSON.parse(run(file, '--format', 'json', 'version')).data
      assert.equal(info.version, version)
      assert.equal(info.git_commit, revision)
      assert.equal(info.build_date, date)
    }
    checksums.push(createHash('sha256').update(readFileSync(file)).digest('hex') + '  ' + name)
  }
}
const manifest = { version, revision, date, framework: pin, toolchain: run('go', 'version'), dirty }
const manifestPath = join(dir, 'manifest.json')
writeFileSync(manifestPath, JSON.stringify(manifest, null, 2) + '\n')
checksums.push(createHash('sha256').update(readFileSync(manifestPath)).digest('hex') + '  manifest.json')
writeFileSync(join(dir, 'checksums.txt'), checksums.join('\n') + '\n')
console.log(JSON.stringify({ ...manifest, dir }))
