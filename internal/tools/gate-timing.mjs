import { spawn } from 'node:child_process'
import { availableParallelism } from 'node:os'
import { createInterface } from 'node:readline'
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

export function parseCPU(report) {
  const cpu = {}
  for (const line of report.split('\n')) {
    const pair = /^(user|sys)\s+(\d+(?:[.,]\d+)?)\s*$/.exec(line.trim())
    if (pair) cpu[pair[1]] = Number(pair[2].replace(',', '.'))
  }
  if (!Number.isFinite(cpu.user + cpu.sys)) return null
  return Math.round(1000 * (cpu.user + cpu.sys))
}

function cpuProbe(timed) {
  if (!timed || !['linux', 'darwin'].includes(process.platform) || !existsSync('/usr/bin/time')) return null
  mkdirSync('.local/quality', { recursive: true })
  const dir = mkdtempSync('.local/quality/cpu-')
  const file = join(dir, 'time')
  return {
    file,
    finish() {
      try {
        return existsSync(file) ? parseCPU(readFileSync(file, 'utf8')) : null
      } finally {
        rmSync(dir, { recursive: true, force: true })
      }
    },
  }
}

// Each process streams output directly. Count cache hits only when requested.
function runGo(step, args, timed) {
  const probe = cpuProbe(timed)
  const started = performance.now()
  const elapsed = () => Math.round(performance.now() - started)
  const options = { stdio: timed ? ['inherit', 'pipe', 'inherit'] : 'inherit' }
  const child = probe
    ? spawn('/usr/bin/time', ['-p', '-o', probe.file, 'go', ...args], options)
    : spawn('go', args, options)
  let spawnedMs = null
  let firstOutputMs = null
  let cached = 0
  let passed = 0
  if (timed) {
    child.once('spawn', () => { spawnedMs = elapsed() })
    child.stdout.once('data', () => { firstOutputMs = elapsed() })
    child.stdout.pipe(process.stdout, { end: false })
    createInterface({ input: child.stdout }).on('line', line => {
      if (/^ok\s/.test(line)) {
        passed++
        if (line.endsWith('(cached)')) cached++
      }
    })
  }
  child.on('error', error => console.error(error.message))
  return new Promise(done => child.on('close', code => {
    const status = code ?? 1
    if (timed) {
      const row = JSON.stringify({
        timestamp: new Date().toISOString(), step, ms: elapsed(), status, spawnedMs, firstOutputMs, cpuMs: probe?.finish() ?? null,
        passed, cached, procs: process.env.GOMAXPROCS || 'auto',
      })
      console.error(row)
      mkdirSync('.local/quality', { recursive: true })
      appendFileSync('.local/quality/command-timings.jsonl', row + '\n')
    }
    if (status) console.error(step + ' failed with status ' + status)
    done(status)
  }))
}

export async function runReferences(modules, jobs, run) {
  if (!modules.length || !/^[1-8]$/.test(String(jobs))) throw new Error('Expected reference modules and REFERENCE_JOBS from 1 to 8')
  let next = 0
  let failed = 0
  async function worker() {
    while (!failed && next < modules.length) {
      const status = await run(modules[next++])
      if (status && !failed) failed = status
    }
  }
  await Promise.all(Array.from({ length: Math.min(Number(jobs), modules.length) }, worker))
  return failed
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [step, ...args] = process.argv.slice(2)
  if (!step || !args.length) throw new Error('Expected a step name and Go arguments')
  if (step === 'reference-vet' || step === 'reference-test') {
    const jobs = process.env.REFERENCE_JOBS ?? Math.min(2, availableParallelism())
    process.exitCode = await runReferences(args, jobs, mod => {
      const dir = mod.slice(0, -'/go.mod'.length)
      console.log('==> ' + dir)
      return runGo(step + '/' + dir, ['-C', dir, step.slice('reference-'.length), './...'], process.env.GATE_TIMING === '1')
    })
  } else {
    process.exitCode = await runGo(step, args, true)
  }
}
