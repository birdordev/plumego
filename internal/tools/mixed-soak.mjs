import { execFileSync } from 'node:child_process'
import { appendFileSync, mkdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const sample = /elapsed=(?:(\d+)h)?(?:(\d+)m)?(\d+(?:\.\d+)?)s requests=(\d+) heap_bytes=(\d+) baseline_bytes=(\d+) goroutines=(\d+) baseline_goroutines=(\d+)$/

// Accept one complete run only. A truncated or concatenated log must not
// silently become a new success record.
export function summarize(log) {
  const lines = log.trim().split(/\r?\n/)
  if (lines.filter(s => s === '=== RUN   TestMixedSoak').length !== 1 ||
      !lines.some(s => /^--- PASS: TestMixedSoak \(/.test(s)) ||
      !lines.includes('PASS') || !/^ok\s/.test(lines.at(-1)) ||
      lines.some(s => /^(?:FAIL|--- FAIL:)/.test(s))) throw Error('Expected one successful Go mixed workload')
  let elapsedMs = 0, requests = 0, samples = 0, maxGapMs = 0
  let baselineBytes, baselineGoroutines, heapBytes, goroutines
  let peakHeapGrowth = 0, peakGoroutineGrowth = 0
  for (const line of lines) {
    if (!line.includes('elapsed=')) continue
    const match = line.match(sample)
    if (!match) throw Error('Malformed mixed workload sample')
    const [h, m, s, count, heap, base, active, initial] = match.slice(1).map(value => Number(value ?? 0))
    const time = Math.round((h * 3600 + m * 60 + s) * 1000)
    baselineBytes ??= base
    baselineGoroutines ??= initial
    if (![time, count, heap, base, active, initial].every(v => Number.isSafeInteger(v) && v > 0) ||
        time <= elapsedMs || count <= requests || count % 12 || base !== baselineBytes || initial !== baselineGoroutines) {
      throw Error('Inconsistent mixed workload sequence')
    }
    maxGapMs = Math.max(maxGapMs, time - elapsedMs)
    elapsedMs = time
    requests = count
    heapBytes = heap
    goroutines = active
    peakHeapGrowth = Math.max(peakHeapGrowth, heap - base)
    peakGoroutineGrowth = Math.max(peakGoroutineGrowth, active - initial)
    samples++
  }
  if (elapsedMs < 3600000 || samples < 100 || maxGapMs > 60000) throw Error('Incomplete hour or excessive sampling gap')
  return { elapsedMs, requests, items: requests / 3, samples, maxGapMs, baselineBytes, heapBytes,
    baselineGoroutines, goroutines, peakHeapGrowth, peakGoroutineGrowth }
}

export function compare(current, reference) {
  if (reference?.workload !== 'http-sqlite-v1' || reference.elapsedMs < 3600000 ||
      ![reference.elapsedMs, reference.requests, reference.peakHeapGrowth, reference.peakGoroutineGrowth]
        .every(v => Number.isSafeInteger(v) && v >= 0) || !reference.requests) throw Error('Invalid mixed workload baseline')
  const failures = []
  // A paced run measures the ability to sustain the schedule, not peak RPS.
  if (current.requests / current.elapsedMs < 0.95 * reference.requests / reference.elapsedMs) failures.push('request pace')
  if (current.peakHeapGrowth > reference.peakHeapGrowth + 2 * 1024 * 1024) failures.push('heap growth')
  if (current.peakGoroutineGrowth > reference.peakGoroutineGrowth + 4) failures.push('goroutine growth')
  return failures
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const reference = JSON.parse(readFileSync('docs/baselines/benchmarks/mixed-soak.json', 'utf8'))
  const current = summarize(readFileSync(process.argv[2], 'utf8'))
  const failures = compare(current, reference)
  const command = (name, args) => execFileSync(name, args, { encoding: 'utf8' }).trim()
  const report = {
    workload: reference.workload, timestamp: new Date().toISOString(),
    revision: command('git', ['rev-parse', 'HEAD']), baselineRevision: reference.revision,
    platform: process.platform, arch: process.arch, go: command('go', ['env', 'GOVERSION']),
    procs: process.env.GOMAXPROCS ?? 'auto', ...current, failures,
  }
  mkdirSync('.local/quality', { recursive: true })
  appendFileSync('.local/quality/mixed-soak.jsonl', JSON.stringify(report) + '\n')
  console.log(JSON.stringify(report, null, 2))
  if (failures.length) process.exitCode = 1
}
