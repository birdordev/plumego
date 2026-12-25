import { spawn } from 'node:child_process'
import { createInterface } from 'node:readline'

// Preserve the gate command's exit status and avoid collecting output in memory.
const [step, ...args] = process.argv.slice(2)
if (!step || !args.length) throw new Error('Expected a step name and Go arguments')
const started = performance.now()
const child = spawn('go', args, { stdio: ['inherit', 'pipe', 'inherit'] })
let cached = 0
let passed = 0
child.stdout.pipe(process.stdout, { end: false })
createInterface({ input: child.stdout }).on('line', line => {
  if (/^ok\s/.test(line)) {
    passed++
    if (line.endsWith('(cached)')) cached++
  }
})
child.on('error', error => console.error(error.message))
child.on('close', code => {
  process.exitCode = code ?? 1
  console.error(JSON.stringify({
    step, ms: Math.round(performance.now() - started), status: process.exitCode,
    passed, cached, procs: process.env.GOMAXPROCS || 'auto',
  }))
})
