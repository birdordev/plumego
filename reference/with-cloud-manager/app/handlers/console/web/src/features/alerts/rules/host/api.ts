import { z } from 'zod'
import { request } from '@/features/session/client'
import { revision, time } from '@/shared/api/fields'
import { hostPressureMetrics } from '@/shared/display/host-pressure'
import { ruleSourceLabel } from '../api'

export const metrics = ['cpu_milli', 'memory_mib', 'filesystem_bp'] as const
export const detailMetrics = ['disk_io_bps', 'disk_busy_bp', 'network_drops_ps', 'network_errors_ps', 'inode_bp', 'swap_bp', 'service_restart_increase'] as const
const pressureMetrics = hostPressureMetrics.map((option) => option.threshold)
export type HostMetric = (typeof metrics)[number] | (typeof detailMetrics)[number] | (typeof pressureMetrics)[number]

const label = z.string().regex(ruleSourceLabel)
const resource = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,255}$/u)
const source = z.object({
  connector: label, resource, last_seen_at: time,
  configured: z.number().int().min(0).max(3), enabled: z.number().int().min(0).max(3),
  detail_configured: z.number().int().min(0).max(detailMetrics.length).optional(),
  detail_enabled: z.number().int().min(0).max(detailMetrics.length).optional(),
  pressure_configured: z.number().int().min(0).max(pressureMetrics.length).optional(),
  pressure_enabled: z.number().int().min(0).max(pressureMetrics.length).optional(),
}).refine((item) => item.enabled <= item.configured &&
  (item.detail_enabled ?? 0) <= (item.detail_configured ?? 0) &&
  (item.pressure_enabled ?? 0) <= (item.pressure_configured ?? 0))
const page = z.object({ items: z.array(source).max(40), next: label.optional() })
const settings = z.object({
  resource, enabled: z.boolean(),
  window_minutes: z.number().int().min(2).max(15),
  threshold: z.number().int().min(1).max(Number.MAX_SAFE_INTEGER),
})
const rule = settings.extend({ metric: z.enum([...metrics, ...detailMetrics, ...pressureMetrics]), revision, updated_at: time })
const list = z.object({ items: z.array(rule.extend({ metric: z.enum(metrics) })).max(metrics.length) })
const detailList = z.object({ items: z.array(rule.extend({ metric: z.enum(detailMetrics) })).max(detailMetrics.length) })
const pressureList = z.object({ items: z.array(rule.extend({
  metric: z.enum(pressureMetrics), threshold: z.number().int().min(1).max(10_000),
})).max(pressureMetrics.length) })
export type HostRule = z.infer<typeof rule>

export function listHostSources(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}

export function readHostRules(target: string, signal: AbortSignal) {
  return request(target, { signal }, list)
}

export function readHostDetailRules(target: string, signal: AbortSignal) {
  return request(target + '/details', { signal }, detailList)
}

export function readHostPressureRules(target: string, signal: AbortSignal) {
  return request(target + '/pressure', { signal }, pressureList)
}

export function saveHostRule(target: string, metric: HostMetric, after: number, value: z.infer<typeof settings>) {
  const body = JSON.stringify({ ...settings.parse(value), after })
  return request(target + '/' + metric, { method: 'PUT', body }, rule)
}
