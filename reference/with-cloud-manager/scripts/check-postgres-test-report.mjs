import { createInterface } from 'node:readline'
import { stdin, stdout, stderr } from 'node:process'
import { pathToFileURL } from 'node:url'

const required = [
  ['with-cloud-manager/internal/identity', 'TestAcceptancePostgresAuthorization'],
  ['with-cloud-manager/internal/inventory', 'TestAcceptancePostgresInventory'],
  ['with-cloud-manager/internal/operations', 'TestAcceptanceLatencyCohortIndexUnderHistoryGrowth'],
  ['with-cloud-manager/internal/operations', 'TestAcceptanceOperationWorkerPools'],
  ...['alibaba-ecs', 'huawei-ecs', 'tencent-cvm'].map((provider) => [
    'with-cloud-manager/app/integration/cloud',
    'TestAcceptancePriorityCloudCapacityReleaseEvidence/' + provider,
  ]),
].sort(([packageA, testA], [packageB, testB]) =>
  (packageA + ' ' + testA).localeCompare(packageB + ' ' + testB))

export async function checkReport(events, out, err) {
  const missing = new Set(required.map((key) => JSON.stringify(key)))
  const output = new Map()
  let failed = false
  for await (const line of events) {
    let event
    try {
      event = JSON.parse(line)
    } catch {
      throw new Error('malformed JSON')
    }
    if (typeof event?.Action !== 'string') throw new Error('missing Action')
    const action = event.Action
    const pkg = event.Package ?? event.ImportPath ?? ''
    const test = event.Test ?? ''
    const key = JSON.stringify([pkg, test])
    switch (action) {
      case 'output':
      case 'build-output': {
        if (typeof event.Output !== 'string') throw new Error('missing Output')
        const recent = output.get(key) ?? []
        if (recent.length === 40) recent.shift()
        recent.push(event.Output)
        output.set(key, recent)
        break
      }
      case 'pass':
        output.delete(key)
        if (test) missing.delete(key)
        else out.write('PASS ' + pkg + ' (' + (event.Elapsed ?? 0).toFixed(2) + 's)\n')
        break
      case 'skip':
        output.delete(key)
        break
      case 'fail':
      case 'build-fail':
        failed = true
        err.write(('FAIL ' + pkg + ' ' + test).trimEnd() + '\n')
        err.write((output.get(key) ?? []).join(''))
        output.delete(key)
        break
    }
  }
  for (const key of missing) {
    err.write('Missing PostgreSQL PASS: ' + JSON.parse(key).join(' ') + '\n')
  }
  if (failed || missing.size) return false
  out.write('Confirmed ' + required.length + ' required PostgreSQL test results\n')
  return true
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const lines = createInterface({ input: stdin, crlfDelay: Infinity })
  try {
    if (!await checkReport(lines, stdout, stderr)) process.exitCode = 1
  } catch (error) {
    stderr.write('Invalid Go test event: ' + error.message + '\n')
    process.exitCode = 1
    lines.close()
    stdin.destroy()
  }
}
