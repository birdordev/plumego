import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, statfsSync } from 'node:fs'
import { join } from 'node:path'
import { Worker, workerData } from 'node:worker_threads'
import { root } from './local-module.mjs'

const mib = 1024 ** 2

export function checkSpace(available, peakMiB) {
  const requiredMiB = peakMiB + Math.max(512, Math.ceil(peakMiB / 2))
  if (!(available >= requiredMiB * mib)) {
    throw new Error('Insufficient temporary space: need ' + requiredMiB + ' MiB', { cause: 'disk-space' })
  }
  return requiredMiB
}

// Sample outside the main thread because Go builds and module extraction block it.
function sample(dir, stats) {
  const result = spawnSync('du', ['-sk', dir], { encoding: 'utf8', timeout: 10000 })
  // Build directories can disappear while du is walking them.
  const kib = Number.parseInt(result.stdout, 10)
  if (Number.isFinite(kib)) {
    Atomics.store(stats, 0, Math.max(kib, Atomics.load(stats, 0)))
    Atomics.add(stats, 1, 1)
  }
}

if (workerData?.upgradeSampler) {
  const { dir, stats } = workerData
  sample(dir, stats)
  // Leave idle time between scans, even when a busy filesystem stalls du.
  function schedule() {
    setTimeout(() => {
      sample(dir, stats)
      schedule()
    }, 5000)
  }
  schedule()
}

export function workspace(name, budgetMiB, parent = join(root, '.local')) {
  mkdirSync(parent, { recursive: true })
  const { bavail, bsize } = statfsSync(parent)
  const requiredMiB = checkSpace(bavail * bsize, budgetMiB)
  const dir = mkdtempSync(join(parent, 'plumego-' + name + '-'))
  const stats = new Int32Array(new SharedArrayBuffer(8))
  // Go ignores go.mod at the system temp root. Keep module and scratch paths distinct.
  const scratch = join(dir, '.tmp')
  let worker
  try {
    mkdirSync(scratch)
    worker = new Worker(new URL(import.meta.url), { execArgv: [], workerData: { upgradeSampler: true, dir, stats } })
  } catch (error) {
    rmSync(dir, { recursive: true, force: true })
    throw error
  }
  const start = performance.now()
  return {
    dir, env: { TMPDIR: scratch, GOTMPDIR: scratch },
    async close() {
      try {
        await worker.terminate()
        sample(dir, stats)
        if (!stats[1]) throw new Error('Temporary space sampling failed')
      } finally {
        rmSync(dir, { recursive: true, force: true, maxRetries: 3 })
      }
      return { peakKiB: stats[0], samples: stats[1], requiredMiB, ms: Math.round(performance.now() - start) }
    },
  }
}
