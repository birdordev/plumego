import { record } from './gate-history.mjs'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

function median(values) {
  const sorted = values.toSorted((a, b) => a - b)
  assert.ok(sorted.length && sorted.every(Number.isFinite), 'Missing or invalid observations')
  const mid = Math.floor(sorted.length / 2)
  return (sorted[mid] + sorted[sorted.length - 1 - mid]) / 2
}

export function parse(output) {
  const samples = {}
  for (const line of output.split('\n')) {
    const match = /^(Benchmark\S+)-4\s+\d+\s+([\d.]+) ns\/op.*?\s+(\d+) B\/op\s+(\d+) allocs\/op/.exec(line)
    if (!match) continue
    const [, name, ns, bytes, allocs] = match
    assert.ok(!samples[name] && +ns > 0, 'Invalid or duplicate sample')
    samples[name] = { ns: +ns, bytes: +bytes, allocs: +allocs }
  }
  for (const name of ['Dispatch/1', 'Dispatch/4096', 'Dispatch/mixed', 'Chain/JSON', 'Chain/Route', 'Chain/ID',
    'Chain/ContextID', 'Chain/Timeout', 'Chain/Gzip', 'Observe']) {
    assert.ok(samples['Benchmark' + name], 'Incomplete benchmark run: ' + name)
  }
  return samples
}

export function compare(pairs, heap) {
  assert.ok(pairs.length >= 10 && heap.length >= 5, 'Insufficient samples')
  const summary = {}
  for (const name of Object.keys(pairs[0].base)) {
    const values = (side, key) => pairs.map(pair => pair[side][name][key])
    const base = values('base', 'ns')
    const candidate = values('candidate', 'ns')
    summary[name] = {
      base: median(base), candidate: median(candidate),
      ratio: median(candidate.map((ns, i) => ns / base[i])),
      bytes: median(values('candidate', 'bytes')), allocs: median(values('candidate', 'allocs')),
    }
  }
  const retained = median(heap)
  const failures = []
  if (retained >= 256 * 1024) failures.push('retained heap')
  if (summary['BenchmarkDispatch/1'].allocs > 2) failures.push('hot allocations')
  for (const [name, result] of Object.entries(summary)) {
    const limit = name === 'BenchmarkDispatch/1' ? 1.05 : 1.20
    if (result.ratio > limit) failures.push(name)
  }
  return { retained, summary, failures }
}

function run(baseDir) {
  assert.ok(baseDir, 'Supply the baseline checkout directory')
  const dir = mkdtempSync(join(tmpdir(), 'plumego-perf-'))
  const env = { ...process.env, GOMAXPROCS: '4', GOWORK: 'off', GOPROXY: 'off' }
  const run = (cmd, args, cwd = dir) => execFileSync(cmd, args, { cwd, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })
  try {
    const probe = resolve('internal/tools/testdata/performance/review_test.go')
    for (const [name, cwd] of Object.entries({ base: baseDir, candidate: '.' })) {
      run('go', ['test', '-c', '-o', join(dir, name), probe], cwd)
    }
    const heap = [...run('./candidate', ['-test.v', '-test.run=^TestRetain$', '-test.count=5'])
      .matchAll(/original delta=(-?\d+)/g)].map(m => Number(m[1]))
    const pairs = []
    for (let i = 0; i < 10; i++) {
      const pair = {}
      for (const name of i % 2 ? ['candidate', 'base'] : ['base', 'candidate']) {
        pair[name] = parse(run('./' + name, ['-test.run=^$', '-test.bench=.', '-test.benchmem', '-test.benchtime=250ms']))
      }
      pairs.push(pair)
    }
    const result = compare(pairs, heap)
    console.log(JSON.stringify({ go: run('go', ['version']).trim(), procs: 4, pairs, heap, ...result }, null, 2))
    record('performance', { ...result, procs: 4, status: Number(result.failures.length > 0) })
    if (result.failures.length) process.exitCode = 1
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) run(process.argv[2])
