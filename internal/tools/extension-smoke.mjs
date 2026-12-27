// Exercise the published module layout without accessing a public proxy.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const repo = fileURLToPath(new URL('../../', import.meta.url))
mkdirSync(join(repo, '.local'), { recursive: true })
const dir = mkdtempSync(join(repo, '.local/extension-'))
const name = 'github.com/acme/plumego-rpc'
const cli = join(dir, 'plumego')
const proxy = join(dir, 'proxy')
const versions = join(proxy, name, '@v')
const app = join(dir, 'consumer')
const author = join(dir, 'author')
const env = { ...process.env, GOWORK: 'off', GOENV: 'off', GOTOOLCHAIN: 'local', GOPROXY: pathToFileURL(proxy).href,
  GOSUMDB: 'off', GONOPROXY: 'none', GOVCS: '*:off', GOMODCACHE: join(dir, 'modules'), GOFLAGS: '-modcacherw' }
function run(cwd, file, ...args) {
  return execFileSync(file, args, { cwd, env, encoding: 'utf8', timeout: 120000 }).trim()
}
function publish(version) {
  const mod = 'module ' + name + '\n\ngo 1.26.0\n'
  const doc = readFileSync(join(repo, 'docs/guides/extension-authoring.md'), 'utf8')
  const manifest = doc.split('```yaml\n')[1].split('```')[0]
  writeFileSync(join(author, 'go.mod'), mod)
  writeFileSync(join(author, 'community-extension.yaml'), manifest)
  writeFileSync(join(author, 'rpc.go'), `package rpc
import ("net/http"; "io")
func Handler(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "${version}") }
`)
  run(author, 'git', 'add', '.')
  run(author, 'git', '-c', 'user.name=fixture', '-c', 'user.email=test@example.invalid', '-c', 'commit.gpgsign=false', 'commit', '-qm', version)
  writeFileSync(join(versions, version + '.mod'), mod)
  writeFileSync(join(versions, version + '.info'), JSON.stringify({ Version: version, Time: '2025-01-01T00:00:00Z' }))
  run(author, 'git', 'archive', '--format=zip', '--prefix=' + name + '@' + version + '/', '-o', join(versions, version + '.zip'), 'HEAD')
}
function install(version, ...args) {
  const before = readFileSync(join(app, 'app.go'))
  const report = JSON.parse(run(app, cli, '--format', 'json', 'add', name, ...args)).data
  assert.equal(report.version, version)
  assert.equal(report.module_added, true)
  assert.deepEqual(readFileSync(join(app, 'app.go')), before)
  assert.equal(run(app, 'go', 'list', '-m', name), name + ' ' + version)
}
try {
  execFileSync('go', ['build', '-mod=readonly', '-o', cli, '.'], { cwd: join(repo, 'cmd/plumego') })
  for (const path of [app, author, versions]) mkdirSync(path, { recursive: true })
  run(author, 'git', 'init', '-q')
  publish('v0.1.0')
  publish('v0.2.0')
  writeFileSync(join(versions, 'list'), 'v0.1.0\nv0.2.0\n')
  run(app, 'go', 'mod', 'init', 'example.com/consumer')
  const source = join(app, 'app.go')
  const original = `package app
import "net/http"
func routes() http.Handler { return http.NewServeMux() }
`
  writeFileSync(source, original)
  install('v0.1.0', '--version', 'v0.1.0')
  writeFileSync(source, `package app
import ("net/http"; "${name}")
func routes() http.Handler { mux := http.NewServeMux(); mux.HandleFunc("/rpc",rpc.Handler); return mux }
`)
  const test = join(app, 'app_test.go')
  writeFileSync(test, `package app
import ("os"; "testing"; "net/http/httptest")
func TestMount(t *testing.T) {
 w:=httptest.NewRecorder()
 routes().ServeHTTP(w, httptest.NewRequest("GET","/rpc",nil))
 if w.Code!=200 || w.Body.String()!=os.Getenv("EXPECTED") {t.Fatal(w.Code,w.Body)}
}
`)
  for (const version of ['v0.1.0', 'v0.2.0']) {
    if (version === 'v0.2.0') install(version)
    env.EXPECTED = version
    run(app, 'go', 'test', '-count=1', './...')
  }
  writeFileSync(source, original)
  writeFileSync(test, `package app
import ("testing"; "net/http/httptest")
func TestRemoved(t *testing.T) {
 w:=httptest.NewRecorder()
 routes().ServeHTTP(w,httptest.NewRequest("GET","/rpc",nil))
 if w.Code!=404 { t.Fatal(w.Code) }
}
`)
  run(app, 'go', 'mod', 'tidy')
  assert.equal(run(app, 'go', 'list', '-m', 'all'), 'example.com/consumer')
  run(app, 'go', 'test', './...')
  console.log('Extension smoke passed: pinned install, mount, latest upgrade, unmount, removal')
} finally {
  rmSync(dir, { recursive: true, force: true })
}
