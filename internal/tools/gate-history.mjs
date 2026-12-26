import { execFileSync } from 'node:child_process'
import { appendFileSync, existsSync, mkdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const path = '.local/quality/history.jsonl'

export function record(target, data) {
  mkdirSync('.local/quality', { recursive: true })
  let revision = null
  try {
    revision = execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim()
  } catch { /* Source archives have no Git metadata. */ }
  const row = { timestamp: new Date().toISOString(), target, revision,
    platform: process.platform, arch: process.arch, procs: process.env.GOMAXPROCS ?? 'auto', ...data }
  appendFileSync(path, JSON.stringify(row) + '\n')
}

export function gateRecord(args) {
  const stages = {}
  let seconds = 0
  let status = 0
  for (const arg of args) {
    const [name, elapsed, code] = arg.split(':')
    stages[name] = { seconds: Number(elapsed), status: Number(code) }
    seconds += Number(elapsed)
    status ||= Number(code)
  }
  const data = { stages, seconds, status, jobs: process.env.REFERENCE_JOBS ?? 'auto' }
  if (stages['quality-check']?.status === 0) {
    const report = '.local/quality/quality-report.json'
    const content = existsSync(report) && readFileSync(report, 'utf8').trim()
    if (content) {
      const rows = JSON.parse(content)
      const branches = rows.filter(r => r.kind === 'branch_count')
      data.quality = { complex: branches.length, decisions: branches.reduce((n, r) => n + r.decisions, 0),
        duplicates: rows.filter(r => r.kind === 'duplicate_body').length,
        reviewSleeps: rows.filter(r => r.kind === 'test_sleep' && r.clock === 'review').length,
        sleeps: rows.filter(r => r.kind === 'test_sleep').length }
    }
  }
  return data
}

export function trends(rows) {
  const groups = new Map()
  for (const row of rows) {
    const key = JSON.stringify([row.target, row.platform, row.arch, row.procs, row.jobs])
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key).push(row)
  }
  return Array.from(groups.values(), group => {
    const latest = group.at(-1)
    const previous = group.slice(0, -1).filter(r => !r.status).slice(-5)
    const timings = previous.map(r => r.seconds).filter(Number.isFinite).sort((a,b) => a-b)
    const mid = Math.floor(timings.length / 2)
    const median = timings.length ? (timings[mid] + timings[timings.length-1-mid]) / 2 : null
    const warnings = []
    if (latest.status) warnings.push('failed')
    else if (timings.length >= 3 && latest.seconds > median * 1.25) warnings.push('duration')
    for (const key of ['complex', 'decisions', 'duplicates', 'reviewSleeps']) {
      if (latest.quality?.[key] > previous.at(-1)?.quality?.[key]) warnings.push(key)
    }
    return { samples: group.length, previousMedianSeconds: median, warnings, latest }
  })
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [target, ...args] = process.argv.slice(2)
  if (target) record(target, gateRecord(args))
  else {
    const rows = existsSync(path) ? readFileSync(path, 'utf8').trim().split('\n').filter(Boolean).map(line => JSON.parse(line)) : []
    console.log(JSON.stringify(trends(rows), null, 2))
  }
}
