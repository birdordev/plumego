import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../../', import.meta.url))
const temp = mkdtempSync(join(tmpdir(), 'first-delivery-'))
const cli = join(temp, 'plumego')
const app = join(temp, 'demo')
const env = { ...process.env, GOWORK: 'off', GIT_AUTHOR_NAME: 'Demo', GIT_AUTHOR_EMAIL: 'demo@example.invalid',
  GIT_COMMITTER_NAME: 'Demo', GIT_COMMITTER_EMAIL: 'demo@example.invalid' }
function run(cwd, command, ...args) {
  return execFileSync(command, args, { cwd, env, encoding: 'utf8', timeout: 120000 })
}
const blocks = locale => [...readFileSync(join(root, 'website/src/content/docs', locale, 'docs/first-delivery.mdx'), 'utf8')
  .matchAll(/^```(\w+)\n([\s\S]*?)^```$/gm)].map(([, lang, text]) => ({ lang, text }))
try {
  const en = blocks('')
  assert.deepEqual(en, blocks('zh'))
  const [test, handler, route] = en.filter(b => b.lang === 'go').map(b => b.text)
  const spec = en.find(b => b.lang === 'yaml').text
  run(join(root, 'cmd/plumego'), 'go', 'build', '-o', cli, '.')
  run(temp, cli, 'new', 'demo')
  const step = (...args) => run(app, ...args)
  step('go', 'mod', 'tidy')
  step(cli, 'doctor')
  step('make', 'gates')
  step('git', 'add', '.')
  step('git', 'commit', '-qm', 'Initial project')
  step(cli, 'agents', 'route', '--task', 'http_endpoint')
  step(cli, 'agents', 'bundle', '--module', 'app', '--task', 'http_endpoint')
  const file = name => join(app, name)
  writeFileSync(file('internal/app/shipping_test.go'), test)
  const check = () => step('go', 'test', './internal/app', '-run', 'TestShipping')
  assert.throws(check, e => e.status === 1 && e.stdout.includes('9999": 404'))
  writeFileSync(file('internal/handler/shipping.go'), handler)
  const routes = file('internal/app/routes.go')
  const marker = 'if err := a.Core.Get("/healthz"'
  writeFileSync(routes, readFileSync(routes, 'utf8').replace(marker, route + marker))
  const api = file('plumego.spec.yaml')
  writeFileSync(api, readFileSync(api, 'utf8').replace('operations:\n', 'operations:\n' + spec))
  step('gofmt', '-w', 'internal/app/routes.go', 'internal/app/shipping_test.go', 'internal/handler/shipping.go')
  check()
  const output = join(temp, 'openapi.json')
  step(cli, 'generate', 'spec', '--strict', '--output', output)
  assert.ok(JSON.parse(readFileSync(output)).paths['/api/v1/shipping'].get)
  step(cli, 'agents', 'validate-diff', '--dry-run')
  step(cli, 'agents', 'validate-diff')
  step('git', 'add', '.')
  step('git', 'commit', '-qm', 'Shipping quote endpoint')
  const mod = join(temp, 'check.mod')
  for (const ext of ['mod', 'sum']) writeFileSync(join(temp, 'check.' + ext), readFileSync(file('go.' + ext)))
  const module = 'github.com/birdordev/plumego'
  step('go', 'mod', 'edit', '-modfile=' + mod, '-replace=' + module + '=' + root)
  assert.ok(step('go', 'list', '-modfile=' + mod, '-m', module).includes('=>'))
  const saved = env.GOFLAGS
  env.GOFLAGS = '-modfile=' + mod
  step('make', 'gates')
  if (saved === undefined) delete env.GOFLAGS
  else env.GOFLAGS = saved
  step('make', 'gates')
  step('git', 'diff', '--exit-code', '--', 'go.mod', 'go.sum')
  console.log('Bilingual examples, negative routing checks, OpenAPI, diff validation, candidate, and rollback passed')
} finally {
  rmSync(temp, { recursive: true, force: true })
}
