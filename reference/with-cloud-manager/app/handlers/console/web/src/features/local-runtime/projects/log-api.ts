import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

const log = z.object({
  id: z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u),
  name: z.string(),
  version: z.string(),
  revision: z.string().regex(/^[a-f0-9]{64}$/u),
  status: z.enum(['pending', 'claimed', 'ready', 'unavailable']),
  expires_at: time,
  result: z.array(z.object({
    at: time,
    level: z.enum(['debug', 'info', 'warn', 'error', 'unknown']),
    code: z.enum(['startup', 'shutdown', 'timeout', 'connection_refused', 'out_of_memory', 'panic', 'health_check', 'other']),
  })).max(100).optional(),
})

export type ProjectLog = z.infer<typeof log>

export function requestProjectLog(target: string, signal: AbortSignal) {
  return request(target, { method: 'POST', signal }, log)
}

export function readProjectLog(target: string, signal: AbortSignal) {
  return request(target, { signal }, log)
}
