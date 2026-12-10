import { z } from 'zod'
import { request } from '@/features/session/client'
import { revision, time } from '@/shared/api/fields'

export const trafficRuleMetrics = ['client_error_rate', 'server_error_rate', 'slow_request_rate'] as const
export type TrafficRuleMetric = (typeof trafficRuleMetrics)[number]

const settings = z.object({
  enabled: z.boolean(), window_minutes: z.number().int().min(5).max(60),
  minimum_requests: z.number().int().min(1).max(1_000_000), threshold_bp: z.number().int().min(1).max(10_000),
})
const rule = settings.extend({ metric: z.enum(trafficRuleMetrics), revision, updated_at: time })
const list = z.object({ items: z.array(rule).max(3) })
export type TrafficRule = z.infer<typeof rule>
export type TrafficRuleSettings = z.infer<typeof settings>

export function readTrafficRules(path: string, signal: AbortSignal) {
  return request(path, { signal }, list)
}

export function saveTrafficRule(path: string, metric: TrafficRuleMetric, after: number, value: TrafficRuleSettings) {
  const body = JSON.stringify({ ...settings.parse(value), after })
  return request(path + '/' + metric, { method: 'PUT', body }, rule)
}
