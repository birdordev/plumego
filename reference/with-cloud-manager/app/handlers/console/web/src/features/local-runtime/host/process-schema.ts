import { z } from 'zod'
import { localPlan } from '../delivery/api'

const count = z.number().int().min(0).max(Number.MAX_SAFE_INTEGER)
const process = z.object({
  pid: count.min(1).max(2 ** 31 - 1),
  start_ticks: count,
  name: z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.@+-]{0,14}$/u),
  state: z.enum(['R', 'S', 'D', 'Z', 'T', 't', 'X', 'x', 'K', 'W', 'P', 'I']),
  threads: count.min(1),
  rss_bytes: count,
  cpu_milli: count.max(100_000_000).optional(),
  termination: localPlan.refine((plan) => plan.kind === 'site-process').optional(),
})

export const hostProcesses = z.object({
  state: z.enum(['complete', 'partial', 'unavailable']),
  truncated: z.boolean(),
  items: z.array(process).max(32),
})

export type HostProcess = z.infer<typeof process>
