import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkReport } from './check-postgres-test-report.mjs'

const requiredPasses = [
  ['internal/identity', 'TestAcceptancePostgresAuthorization'],
  ['internal/inventory', 'TestAcceptancePostgresInventory'],
  ['internal/operations', 'TestAcceptanceLatencyCohortIndexUnderHistoryGrowth'],
  ['internal/operations', 'TestAcceptanceOperationWorkerPools'],
  ...['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'].map((provider) => [
    'app/integration/cloud', 'TestAcceptancePriorityCloudCapacityReleaseEvidence/' + provider,
  ]),
].map(([pkg, name]) => ({ Action: 'pass', Package: 'with-cloud-manager/' + pkg, Test: name }))

async function run(events) {
  let stdout = ''
  let stderr = ''
  const passed = await checkReport(
    events.map((event) => JSON.stringify(event)),
    { write: (value) => { stdout += value } },
    { write: (value) => { stderr += value } },
  )
  return { passed, stdout, stderr }
}

test('requires individual PostgreSQL passes, including all three provider subtests', async () => {
  const pkg = requiredPasses[0].Package
  const packagePass = { Action: 'pass', Package: pkg, Elapsed: 1.25 }
  const passing = await run([...requiredPasses, packagePass])
  assert.deepEqual(passing, {
    passed: true, stdout: 'PASS ' + pkg + ' (1.25s)\nConfirmed 7 required PostgreSQL test results\n', stderr: '',
  })

  const skipping = await run([{ ...requiredPasses[0], Action: 'skip' }, ...requiredPasses.slice(1), packagePass])
  assert.equal(skipping.passed, false)
  assert.match(skipping.stderr, /Missing PostgreSQL PASS: .*TestAcceptancePostgresAuthorization/)
})

test('fails for build errors and prints only the last 40 events for that package', async () => {
  const build = { ImportPath: 'with-cloud-manager/broken' }
  const messages = Array.from({ length: 41 }, (_, index) => ({
    ...build, Action: 'build-output', Output: 'line ' + index + '\n',
  }))
  const result = await run([...requiredPasses, ...messages, { ...build, Action: 'build-fail' }])
  assert.equal(result.passed, false)
  assert.match(result.stderr, /FAIL with-cloud-manager\/broken\nline 1\n/)
  assert.match(result.stderr, /line 40\n$/)
  assert.doesNotMatch(result.stderr, /line 0\n/)
})

test('rejects invalid Go test events', async () => {
  await assert.rejects(run([{}]), /missing Action/)
})
