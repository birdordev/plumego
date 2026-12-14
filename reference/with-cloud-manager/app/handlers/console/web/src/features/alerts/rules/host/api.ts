import { z } from 'zod'
import { request } from '@/features/session/client'
import { revision, time } from '@/shared/api/fields'
import { ruleSourceLabel } from '../api'

export const metrics = ['cpu_milli', 'memory_mib', 'filesystem_bp'] as const
export type HostMetric = (typeof metrics)[number]

const label = z.string().regex(ruleSourceLabel)
const resource = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,255}$/u)
const source = z.object({
  connector: label, resource, last_seen_at: time,
  configured: z.number().int().min(0).max(3), enabled: z.number().int().min(0).max(3),
}).refine((item) => item.enabled <= item.configured)
const page = z.object({ items: z.array(source).max(40), next: label.optional() })
const settings = z.object({
  resource, enabled: z.boolean(),
  window_minutes: z.number().int().min(2).max(15),
  threshold: z.number().int().min(1).max(8_589_934_591),
})
const rule = settings.extend({ metric: z.enum(metrics), revision, updated_at: time })
const list = z.object({ items: z.array(rule).max(3) })
export type HostRule = z.infer<typeof rule>

export function listHostSources(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}

export function readHostRules(target: string, signal: AbortSignal) {
  return request(target, { signal }, list)
}

export function saveHostRule(target: string, metric: HostMetric, after: number, value: z.infer<typeof settings>) {
  const body = JSON.stringify({ ...settings.parse(value), after })
  return request(target + '/' + metric, { method: 'PUT', body }, rule)
}
