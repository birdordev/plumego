import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

export const states = ['ready', 'unhealthy', 'pending', 'unknown', 'terminating', 'completed'] as const
const count = z.number().int().nonnegative()
const scope = z.object({
  cluster: z.string(), namespace: z.string(), site: z.string(), connector: z.string(),
  observed_at: time.optional(), log_available: z.boolean(), history_available: z.boolean(), source_status: z.enum(['pending', 'current', 'stale', 'revoked']),
})
const usage = z.object({ sampled_at: time, cpu_milli: count, memory_bytes: count, containers: count })
const container = z.object({
  name: z.string(), ready: z.boolean(), init: z.boolean().optional(),
  state: z.enum(['running', 'waiting', 'terminated', 'unknown']), restarts: count,
  reason: z.string().optional(), last_exit: z.string().optional(),
  cpu_request_milli: count.optional(), cpu_limit_milli: count.optional(),
  memory_request_bytes: count.optional(), memory_limit_bytes: count.optional(),
})
const pod = z.object({
  uid: z.string(), name: z.string(), node: z.string().optional(), phase: z.string(),
  created_at: time, release_operation: z.string().optional(), state: z.enum(states), ready: z.boolean(), reason: z.string().optional(),
  containers: z.array(container).min(1).max(64), usage: usage.optional(),
  owner: z.object({ uid: z.string(), kind: z.string(), name: z.string() }).optional(),
})
const overview = z.object({
  scope, total: count, ready: count, unhealthy: count, pending: count, unknown: count, terminating: count,
  completed: count, measured: count, usage: usage.optional(),
})
const series = z.object({
  source: z.string(), step_seconds: count,
  points: z.array(z.object({ at: time, cpu_milli: count, memory_bytes: count, measured: count, value: z.number().nonnegative().optional() })).max(241),
})
const scopePage = z.object({ items: z.array(scope).max(100), next_cluster: z.string().optional(), next_namespace: z.string().optional() })
const podsPage = z.object({ scope, items: z.array(pod).max(100), next: z.string().optional() })
const detail = z.object({ scope, pod })

export type Scope = z.infer<typeof scope>
export type Pod = z.infer<typeof pod>
export type Overview = z.infer<typeof overview>
export type Series = z.infer<typeof series>
export type Container = z.infer<typeof container>

export function readScopes(path: string, signal: AbortSignal) { return request(path, { signal }, scopePage) }
export function bindScope(path: string, binding: Pick<Scope, 'cluster' | 'namespace' | 'site' | 'connector'>, signal: AbortSignal) {
  return request(path, { method: 'POST', body: JSON.stringify(binding), signal }, scope)
}
export function readOverview(path: string, signal: AbortSignal) { return request(path, { signal }, overview) }
export function readPods(path: string, signal: AbortSignal) { return request(path, { signal }, podsPage) }
export function readPod(path: string, signal: AbortSignal) { return request(path, { signal }, detail) }
export function readSeries(path: string, signal: AbortSignal) { return request(path, { signal }, series) }

const event = z.object({ uid: z.string(), pod_uid: z.string(), pod_name: z.string(),
  reason: z.string(), type: z.enum(['Normal', 'Warning']), count, at: time })
const eventPage = z.object({ items: z.array(event).max(50) })
const log = z.object({
  id: z.string(), status: z.enum(['pending', 'claimed', 'ready', 'unavailable']), expires_at: time,
  result: z.array(z.object({
    at: time, level: z.enum(['debug', 'info', 'warn', 'error', 'unknown']),
    code: z.enum(['startup', 'shutdown', 'timeout', 'connection_refused', 'out_of_memory', 'panic', 'health_check', 'other']),
  })).max(500).optional(),
})
export type PodEvent = z.infer<typeof event>
export type PodLog = z.infer<typeof log>
export function readEvents(path: string, signal: AbortSignal) { return request(path, { signal }, eventPage) }
export function readLog(path: string, signal: AbortSignal) { return request(path, { signal }, log) }
export function requestLog(path: string, signal: AbortSignal, container: string, previous: boolean) {
  return request(path, { signal, method: 'POST', body: JSON.stringify({ container, previous, lines: 100 }) }, log)
}
