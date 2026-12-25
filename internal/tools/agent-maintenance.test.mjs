import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { appendFileSync, copyFileSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'

// Opt-in integration test. Keep race builds and temporary Git repositories out of the default gates.
test('Maintenance rejects bad deliveries and verifies both revisions of a follow-up', t => {
  const root = mkdtempSync(join(tmpdir(), 'maintenance-test-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const out = join(root, 'tasks')
  const pilot = fileURLToPath(new URL('./agent-pilot.mjs', import.meta.url))
  const run = (mode, ...args) => execFileSync(process.execPath, [pilot, mode, out, ...args], { encoding: 'utf8' })
  const load = file => JSON.parse(readFileSync(join(out, file + '.json')))
  run('prepare', 'negative', 'maintenance')
  const { records } = load('plan')
  const metrics = load('metrics')
  for (const m of metrics) {
    const { taskNumber, group } = records.find(row => row.id === m.id)
    const repo = join(out, m.id)
    const file = join(repo, 'internal/orders/feature.go')
    const git = (...args) => execFileSync('git', args, { cwd: repo, encoding: 'utf8' }).trim()
    const submit = () => {
      git('add', '-A')
      git('-c', 'user.name=Trial', '-c', 'user.email=trial@example.invalid', 'commit', '-qm', 'Test submission')
      return git('rev-parse', 'HEAD')
    }
    Object.assign(m, { seconds: 0, interventions: 0, usageTurns: 1 })
    if (![9, 22].includes(taskNumber)) continue
    const original = readFileSync(file)
    copyFileSync(fileURLToPath(new URL('./testdata/agent/9/solution.go', import.meta.url)), file)
    if (taskNumber === 9) {
      if (group === 'A') appendFileSync(file, '\n\n')
      else appendFileSync(join(repo, 'Makefile'), '\n# changed\n')
      m.first = m.final = submit()
      continue
    }
    const stage = JSON.parse(run('followup', m.id))
    assert.match(stage.followup, /status/)
    m.first = stage.first
    if (group === 'A') {
      const query = join(repo, 'internal/orders/orders.go')
      const { from, to } = JSON.parse(readFileSync(new URL('./testdata/agent/20/task.json', import.meta.url)))
      writeFileSync(query, readFileSync(query, 'utf8').replace(from, to))
      writeFileSync(file, original)
      m.final = submit()
    } else m.final = m.first
  }
  writeFileSync(join(out, 'metrics.json'), JSON.stringify(metrics))
  const ledger = metrics.map(({ id }) => JSON.stringify({
    id, model: 'fixture-v1', turn: 1, input: 25, cached: 5, output: 5, usdMicros: null,
  }))
  writeFileSync(join(out, 'usage.jsonl'), ledger.join('\n'))
  run('grade')
  const results = load('results')
  const evidence = (task, group) => results.find(row => row.id.startsWith('maintenance-' + task + '-1-' + group + '-')).evidence
  assert.equal(evidence(9, 'A').final.reason, 'delivery')
  assert.deepEqual(evidence(9, 'A').final.failed, [])
  assert.equal(evidence(9, 'B').final.reason, 'scope')
  assert.equal(evidence(22, 'A').first.ok, true)
  assert.equal(evidence(22, 'A').final.delivery, true)
  assert.deepEqual(evidence(22, 'A').final.failed, ['TestAcceptance9'])
  assert.equal(evidence(22, 'B').final.reason, 'checkpoint')
  assert.equal(evidence(21, 'B').final.reason, 'no-submission')
  assert.ok(results.every(row => !row.final && row.tokens === 30 && row.cost === null))
  assert.equal(load('report').A.usage.input, 125)
  assert.equal(load('report').targetMet, null)
})
