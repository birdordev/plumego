import { spawn, spawnSync } from 'node:child_process'
import { availableParallelism, loadavg } from 'node:os'
import { createInterface } from 'node:readline'
import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

// CLI stages run from cmd/plumego. Keep all measurements in the same history.
const qualityDir = fileURLToPath(new URL('../../.local/quality/', import.meta.url))

export function parseCPU(report) {
  const cpu = {}
  for (const line of report.split('\n')) {
    const pair = /^(user|sys)\s+(\d+(?:[.,]\d+)?)\s*$/.exec(line.trim())
    if (pair) cpu[pair[1]] = Number(pair[2].replace(',', '.'))
  }
  if (!Number.isFinite(cpu.user + cpu.sys)) return null
  return Math.round(1000 * (cpu.user + cpu.sys))
}

// Context switches and filesystem operations are counts, not wait durations.
export function parseResources(report) {
  const resources = { cpuMs: parseCPU(report) }
  for (const [field, label] of Object.entries({
    voluntarySwitches: 'voluntary context switches',
    involuntarySwitches: 'involuntary context switches',
    blockReads: 'block input operations',
    blockWrites: 'block output operations',
    majorFaults: 'page faults',
  })) {
    const line = report.split('\n').map(s => s.trim()).find(s => s.endsWith(' ' + label))
    const value = line?.split(/\s+/)[0]
    resources[field] = /^\d+$/.test(value) ? Number(value) : null
  }
  return resources
}

function resourceFlags() {
  const flags = process.platform === 'darwin' ? ['-lp'] : [
    '-f', 'user %U\nsys %S\n%w voluntary context switches\n%c involuntary context switches\n%I block input operations\n%O block output operations\n%F page faults',
  ]
  // Restricted hosts can deny the sysctl needed by BSD time -l.
  const test = spawnSync('/usr/bin/time', [...flags, '/usr/bin/true'], { stdio: 'ignore' })
  return test.status === 0 ? flags : ['-p']
}

let timingFlags
function cpuProbe(timed) {
  if (!timed || !['linux', 'darwin'].includes(process.platform) || !existsSync('/usr/bin/time')) return null
  mkdirSync(qualityDir, { recursive: true })
  const dir = mkdtempSync(join(qualityDir, 'cpu-'))
  const file = join(dir, 'time')
  return {
    file,
    flags: timingFlags ??= resourceFlags(),
    finish() {
      try {
        return parseResources(existsSync(file) ? readFileSync(file, 'utf8') : '')
      } finally {
        rmSync(dir, { recursive: true, force: true })
      }
    },
  }
}

// Each process streams output directly. Count cache hits only when requested.
function runGo(step, args, timed, program = 'go') {
  const probe = cpuProbe(timed)
  const started = performance.now()
  const elapsed = () => Math.round(performance.now() - started)
  const options = { stdio: timed ? ['inherit', 'pipe', 'inherit'] : 'inherit' }
  const child = probe
    ? spawn('/usr/bin/time', [...probe.flags, '-o', probe.file, program, ...args], options)
    : spawn(program, args, options)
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
        timestamp: new Date().toISOString(), step, ms: elapsed(), status, spawnedMs, firstOutputMs, ...(probe?.finish() ?? parseResources('')),
        load1: loadavg()[0], parallelism: availableParallelism(),
        passed, cached, procs: process.env.GOMAXPROCS || 'auto',
      })
      console.error(row)
      mkdirSync(qualityDir, { recursive: true })
      appendFileSync(join(qualityDir, 'command-timings.jsonl'), row + '\n')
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

// Long jobs at the end of a queue can leave all but one worker idle.
// Reorder only the current checkout's module list. A timing file can never
// supply commands, module paths or test results.
export function orderReferences(modules, samples) {
  const median = name => {
    const times = samples.map(row => row?.[name]).filter(ms => Number.isSafeInteger(ms) && ms >= 0).sort((a,b) => a-b)
    return times[Math.floor(times.length / 2)] ?? 0
  }
  const weights = new Map(modules.map(name => [name, median(name)]))
  return [...modules].sort((a, b) => weights.get(b) - weights.get(a))
}

async function referenceStage(step, modules, jobs) {
  const file = join(qualityDir, step + '.json')
  const profile = [process.platform, process.arch, process.env.GOMAXPROCS, process.env.GOFLAGS?.match(/(?:^|\s)-p=(\d+)(?:\s|$)/)?.[1],
    process.env.GATE_CACHE, process.env.GATE_TIMING, String(jobs)]
  let samples = []
  try {
    const saved = JSON.parse(readFileSync(file, 'utf8'))
    if (JSON.stringify(saved.profile) === JSON.stringify(profile) && Array.isArray(saved.samples)) {
      samples = saved.samples.slice(-5)
    }
  } catch { /* Cold start or incomplete local history. */ }
  const elapsed = {}
  const queue = Number(jobs) > 1 ? orderReferences(modules, samples) : modules
  const status = await runReferences(queue, jobs, async mod => {
    const dir = mod.slice(0, -'/go.mod'.length)
    console.log('==> ' + dir)
    const start = performance.now()
    const result = await runGo(step + '/' + dir, ['-C', dir, step.slice('reference-'.length), './...'], process.env.GATE_TIMING === '1')
    elapsed[mod] = Math.round(performance.now() - start)
    return result
  })
  if (!status) {
    const tmp = file + '.' + process.pid
    try {
      mkdirSync(qualityDir, { recursive: true })
      writeFileSync(tmp, JSON.stringify({ profile, samples: [...samples.slice(-4), elapsed] }), { flag: 'wx' })
      renameSync(tmp, file)
    } catch (err) {
      console.error('Could not save reference timings:', err.message)
      if (err.code !== 'EEXIST') {
        try { rmSync(tmp, { force: true }) } catch { /* Optional local history. */ }
      }
    }
  }
  return status
}

async function runBoundary(checks) {
  mkdirSync('.local', { recursive: true })
  const shared = process.env.PLUMEGO_CHECK_BIN
  const dir = shared || mkdtempSync('.local/boundary.')
  try {
    if (!shared) {
      const packages = checks.map(name => './internal/checks/' + name)
      const status = await runGo('boundary-build', ['build', '-o', dir + '/', ...packages], true)
      if (status) return status
    }
    for (const name of checks) {
      const args = name === 'deprecation-inventory' ? ['-strict'] : []
      const result = await runGo(name, args, true, join(dir, name))
      if (result) return result
    }
    return 0
  } finally {
    if (!shared) rmSync(dir, { recursive: true, force: true })
  }
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [step, ...args] = process.argv.slice(2)
  if (!step || !args.length) throw new Error('Expected a step name and Go arguments')
  if (step === 'boundary-check') {
    process.exitCode = await runBoundary(args)
  } else if (step === 'reference-vet' || step === 'reference-test') {
    const jobs = process.env.REFERENCE_JOBS ?? Math.min(2, availableParallelism())
    process.exitCode = await referenceStage(step, args, jobs)
  } else {
    process.exitCode = await runGo(step, args, true)
  }
}
