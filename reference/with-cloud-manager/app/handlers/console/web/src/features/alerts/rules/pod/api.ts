import { z } from 'zod'
import { request } from '@/features/session/client'
import { revision, time } from '@/shared/api/fields'

export const podThresholdConditions = ['unhealthy', 'pending'] as const
const settings = z.object({
  enabled: z.boolean(),
  minimum_pods: z.number().int().min(1).max(10000),
  duration_minutes: z.number().int().min(1).max(60),
})
const rule = settings.extend({ condition: z.enum(podThresholdConditions), revision, updated_at: time })
const rules = z.object({ items: z.array(rule).max(podThresholdConditions.length) })

export type PodThreshold = z.infer<typeof rule>
export type PodThresholdCondition = PodThreshold['condition']

export function readPodThresholds(path: string, signal: AbortSignal) {
  return request(path, { signal }, rules)
}

export function savePodThreshold(path: string, condition: PodThresholdCondition, after: number, values: z.infer<typeof settings>) {
  return request(path + '/' + condition, { method: 'PUT', body: JSON.stringify({ ...settings.parse(values), after }) }, rule)
}
