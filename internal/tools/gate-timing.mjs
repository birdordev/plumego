import { spawn } from 'node:child_process'
import { availableParallelism } from 'node:os'
import { createInterface } from 'node:readline'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

// Each process streams output directly. Count cache hits only when requested.
function runGo(step, args, timed) {
  const started = performance.now()
  const child = spawn('go', args, { stdio: timed ? ['inherit', 'pipe', 'inherit'] : 'inherit' })
  let cached = 0
  let passed = 0
  if (timed) {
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
    if (timed) console.error(JSON.stringify({
      step, ms: Math.round(performance.now() - started), status,
      passed, cached, procs: process.env.GOMAXPROCS || 'auto',
    }))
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
