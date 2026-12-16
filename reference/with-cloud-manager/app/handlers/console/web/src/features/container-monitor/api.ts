import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

const count = z.number().int().nonnegative()
export const sourceSchema = z.object({
  connector: z.string(), engine: z.string(), colima: z.string().optional(),
  runtime: z.enum(['docker', 'containerd', 'podman']).default('docker'), namespace: z.string().optional(),
  status: z.enum(['current', 'stale', 'unavailable', 'revoked']),
  observed_at: time.optional(), logs_available: z.boolean(),
})
const sample = z.object({
  at: time, cpu_milli: count.optional(), memory_bytes: count.optional(),
  rx_bytes_per_second: count.optional(), tx_bytes_per_second: count.optional(),
})
const lifecycle = z.enum(['created', 'running', 'paused', 'restarting', 'removing', 'exited', 'dead', 'unknown'])
const health = z.enum(['none', 'starting', 'healthy', 'unhealthy'])
const container = z.object({
  id: z.string(), name: z.string(), state: lifecycle, health, created_at: time, started_at: time.optional(),
  compose_project: z.string().optional(), compose_service: z.string().optional(), image_id: z.string().optional(),
  restarts: count, oom_killed: z.boolean().optional(), exit_code: z.number().int().optional(), usage: sample.optional(),
})
const sourcePage = z.object({ items: z.array(sourceSchema).max(50), next: z.string().optional() })
const list = z.object({
  source: sourceSchema, items: z.array(container).max(50), next: z.string().optional(),
  projects: z.array(z.string()).max(129), total: count, running: count, unhealthy: count, stopped: count,
  measured: count, usage: sample.optional(),
})
const history = z.object({ points: z.array(sample).max(241), step_seconds: z.number().int().positive() })
const event = z.object({
  at: time, code: z.enum(['discovered', 'removed', 'state_changed', 'health_changed', 'restarted', 'oom_killed']),
})
const diagnostics = z.object({
  id: z.string(), status: z.enum(['pending', 'claimed', 'ready', 'unavailable']), expires_at: time,
  result: z.array(z.object({
    at: time, level: z.enum(['debug', 'info', 'warn', 'error', 'unknown']),
    code: z.enum(['startup', 'shutdown', 'timeout', 'connection_refused', 'out_of_memory', 'panic', 'health_check', 'other']),
  })).max(100).optional(),
})

export type ContainerSource = z.infer<typeof sourceSchema>
export type RuntimeContainer = z.infer<typeof container>
export type ContainerPage = z.infer<typeof list>
export type ContainerSample = z.infer<typeof sample>
export type ContainerEvent = z.infer<typeof event>
export type ContainerDiagnostics = z.infer<typeof diagnostics>

export function readContainerSources(path: string, signal: AbortSignal) { return request(path, { signal }, sourcePage) }
export function readRuntimeContainers(path: string, signal: AbortSignal) { return request(path, { signal }, list) }
export function readRuntimeContainer(path: string, signal: AbortSignal) { return request(path, { signal }, container) }
export function readContainerHistory(path: string, signal: AbortSignal) { return request(path, { signal }, history) }
export function readContainerEvents(path: string, signal: AbortSignal) { return request(path, { signal }, z.array(event).max(50)) }
export function readContainerDiagnostics(path: string, signal: AbortSignal) { return request(path, { signal }, diagnostics) }
export function requestContainerDiagnostics(path: string, signal: AbortSignal) {
  return request(path, { method: 'POST', body: '{}', signal }, diagnostics)
}

export function containerSourceURL(base: string, connector: string, engine: string) {
  return base + '/local-connectors/' + encodeURIComponent(connector) + '/container-monitor/' + encodeURIComponent(engine)
}
