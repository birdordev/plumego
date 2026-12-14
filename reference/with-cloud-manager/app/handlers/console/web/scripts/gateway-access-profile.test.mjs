import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import ts from 'typescript'

const source = readFileSync(new URL('../src/features/local-runtime/delivery/gateway-access/profile.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { target: ts.ScriptTarget.ES2023, module: ts.ModuleKind.ESNext },
})
const { readGatewayProfile, scopeDraft, compilePolicy, gatewayCandidate } = await import('data:text/javascript,' +
  encodeURIComponent(outputText.replace("from 'zod'", 'from ' + JSON.stringify(import.meta.resolve('zod')))))

const original = {
  name: 'managed',
  version: 'v1',
  admin_socket: '/run/private/caddy.sock',
  tls_port: 443,
  access_policy: { deny_path_prefixes: ['/private'] },
  sites: [
    { domain: 'app.example.test', bundle: '/var/lib/gateway/app/1/bundle.json', access_policy: { log_blocks: true } },
    { domain: 'shop.example.test', native_lnmp: { profile: '/var/lib/gateway/shop/2/profile.json', release: '2' } },
  ],
}
const fixture = () => readGatewayProfile(JSON.stringify(original))

test('edits separate scopes while preserving route origins and unrelated configuration', () => {
  const profile = fixture()
  const global = scopeDraft(profile, '')
  const local = scopeDraft(profile, 'app.example.test')
  local.rules.push({ id: 'preview', path: '/forms', methods: 'HEAD POST',
    headers: 'X-Release-Mode=preview', query: 'channel=beta=2' })
  global.paths += '\n/maintenance'
  const result = gatewayCandidate(profile, 'v2', new Map([['app.example.test', local], ['', global]]))
  assert.deepEqual(result.scopes, ['app.example.test', ''])
  assert.equal(result.filename, 'managed-v2.json')
  assert.deepEqual(JSON.parse(result.raw), {
    ...original, version: 'v2', access_policy: { deny_path_prefixes: ['/private', '/maintenance'] },
    sites: [
      { ...original.sites[0], access_policy: { log_blocks: true, deny_requests: [{
        id: 'preview', path_prefix: '/forms', methods: ['HEAD', 'POST'], headers: { 'X-Release-Mode': 'preview' },
        query: { channel: 'beta=2' },
      }] } },
      original.sites[1],
    ],
  })
  assert.deepEqual(profile, original)
  assert.ok(readGatewayProfile(result.raw))
})

test('supports removing an entire policy and rejects no-op or stale release versions', () => {
  const profile = fixture()
  const changes = new Map([['', { ...scopeDraft(profile, ''), paths: '' }]])
  assert.equal(gatewayCandidate(profile, 'v1', changes), undefined)
  assert.equal(gatewayCandidate(profile, '../other', changes), undefined)
  assert.equal(gatewayCandidate(profile, 'v2', new Map([['', scopeDraft(profile, '')]])), undefined)
  assert.equal(Object.hasOwn(JSON.parse(gatewayCandidate(profile, 'v2', changes).raw), 'access_policy'), false)
  assert.equal(gatewayCandidate(profile, 'v2', new Map([['missing.example.test', scopeDraft(profile, '')]])), undefined)
})

test('rejects secret predicates, case-insensitive header duplicates, traversal and invalid CIDRs', () => {
  const draft = scopeDraft(fixture(), '')
  const rule = { id: 'preview', path: '/forms', methods: 'POST', headers: '', query: '' }
  for (const invalid of [
    { headers: 'Authorization=example' }, { headers: 'X-A=one\nx-a=two' }, { headers: 'X-Forwarded-For=one' },
    { query: 'access_token=secret' }, { query: 'a=one\na=two' }, { query: 'channel={value}' },
    { query: 'channel=\t' }, { path: '/forms/../admin' }, { methods: 'post' },
  ]) {
    assert.equal(compilePolicy({ ...draft, rules: [{ ...rule, ...invalid }] }, false), undefined)
  }
  assert.equal(compilePolicy({ ...draft, rules: [rule, rule] }, false), undefined)
  assert.equal(compilePolicy({ ...draft, allow: '192.0.2.0/24' }, true), undefined)
  assert.equal(compilePolicy({ ...draft, deny: '192.0.2.0/99' }, false), undefined)
})

test('rejects lifecycle operations, duplicate site scopes and incompatible policy fields on import', () => {
  for (const profile of [
    { ...original, lifecycle: 'retire' },
    { ...original, sites: [original.sites[0], original.sites[0]] },
    { ...original, access_policy: { deny_paths: ['/private'] } },
    { ...original, oversized: 'x'.repeat(64 * 1024) },
  ]) assert.equal(readGatewayProfile(JSON.stringify(profile)), undefined)
})

test('round-trips a literal request body and requires explicit write methods', () => {
  const profile = fixture()
  const draft = scopeDraft(profile, '')
  const rule = { id: 'forms', path: '/forms', methods: 'POST PATCH', headers: '', query: '', body: 'revision={preview}*' }
  const changes = new Map([['', { ...draft, rules: [rule] }]])
  const candidate = gatewayCandidate(profile, 'v2', changes)
  const reloaded = readGatewayProfile(candidate.raw)
  assert.deepEqual(scopeDraft(reloaded, '').rules, [rule])
  for (const invalid of [{ methods: '' }, { methods: 'GET POST' }, { body: 'x'.repeat(129) }, { body: ' revision' }]) {
    assert.equal(compilePolicy({ ...draft, rules: [{ ...rule, ...invalid }] }, false), undefined)
  }
})
