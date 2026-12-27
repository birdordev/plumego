import assert from 'node:assert/strict'
import test from 'node:test'
import { verifyContracts } from './adapter-contract.mjs'
import { verifyTemplates, verifyReferences } from './compatibility.mjs'
import { archiveVersion } from './local-module.mjs'

test('successful exit without each named contract is insufficient', () => {
  const check = (...actions) => verifyContracts(actions.map(Action => JSON.stringify({ Test: 'test', Action })).join('\n'), ['test'])
  assert.deepEqual(check('run', 'pass'), ['test'])
  for (const events of [['run'], ['skip'], ['fail'], ['pass', 'pass'], ['skip', 'pass']]) {
    assert.throws(() => check(...events))
  }
})

test('a reference rollback must use the original consumer and version', () => {
  const base = 'base', head = 'head', go = 'go'
  const rows = []
  function add(app, stage, consumer, framework) {
    rows.push({ app, stage, consumer, framework, head, go, base, scenario: 'archive', selected: archiveVersion(framework), passed: true })
  }
  for (const app of ['standard-service', 'production-service', 'with-sql', 'with-ai', 'with-gateway', 'with-messaging']) {
    add(app, 'baseline', base, base)
    add(app, 'candidate', base, head)
    add(app, 'rollback', base, base)
  }
  for (const app of ['with-ai', 'with-sql', 'with-scheduler']) add(app, 'current', head, head)
  rows.push({ head, base, go, fixed: 18, current: 3, firstFailure: null })
  const verify = rows => verifyReferences(rows, head, base, go)
  verify(rows)
  assert.throws(() => verify(rows.slice(1)))
  for (const change of [{ consumer: head }, { selected: archiveVersion(head) }, { go: 'other' }, { passed: false }]) {
    assert.throws(() => verify(rows.with(2, { ...rows[2], ...change })))
  }
})

test('each template needs both versions, the same CLI and business probes', () => {
  const names = ['canonical', ...Array.from({ length: 10 }, (_, i) => 'template' + i)]
  const cliSHA256 = 'a'.repeat(64)
  const commit = 'head'
  const rows = ['pin', 'archive'].flatMap(scenario => names.map(template => {
    const pin = scenario === 'pin' ? 'v1' : archiveVersion(commit)
    const stages = ['generate', 'build', 'ready', 'request', 'shutdown']
    if (template === 'canonical') stages.push('restart', 'handoff')
    return { template, cliSHA256, scenario, pin, selected: pin, stages, commit, shutdown: 'clean', passed: true }
  }))
  rows.push({ total: 22, failures: [], commit, cliSHA256 }, { commit, resources: { samples: 1 } })
  const verify = rows => verifyTemplates(rows, commit, 'v1', names)
  verify(rows)
  assert.throws(() => verify(rows.slice(1)))
  assert.throws(() => verify(rows.with(0, rows[1])))
  for (const change of [{ cliSHA256: 'other' }, { selected: 'v1' }, { stages: [] }, { shutdown: 'failed' }]) {
    assert.throws(() => verify(rows.with(11, { ...rows[11], ...change })))
  }
})
