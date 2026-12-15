import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'

const count = z.number().int().nonnegative()
const site = z.object({
  id: z.string(), format: z.enum(['nginx', 'caddy']), last_seen_at: time, gaps: count, dropped: count,
  health_at: time.optional(), health_status: z.enum(['pending', 'current', 'stale', 'unavailable']).optional(),
  cursor_ready: z.boolean().optional(),
})
const counts = z.object({
  requests: count, page_views: count, bytes_in: count, bytes_out: count, redirects: count,
  client_errors: count, server_errors: count, slow_requests: count, gateway_blocks: count.default(0),
})
const quantiles = z.object({
  p50_ms: count.optional(), p95_ms: count.optional(), p50_overflow: z.boolean().optional(), p95_overflow: z.boolean().optional(),
})
const sites = z.object({ items: z.array(site).max(16) })
const history = z.object({
  site, route: z.string().optional(), total: counts, latency: quantiles, step_seconds: count.positive(),
  gateway_rules: z.object({ items: z.array(z.object({ rule: z.string(), blocks: count })).max(20), other: count }).optional(),
  items: z.array(counts.extend({ at: time })).max(350),
  routes: z.array(z.object({ name: z.string(), requests: count, client_errors: count, server_errors: count, gateway_blocks: count.default(0) })).max(20),
})

export function readTrafficSites(url: string, signal: AbortSignal) {
  return request(url, { signal }, sites)
}

export function readTrafficHistory(url: string, signal: AbortSignal) {
  return request(url, { signal }, history)
}
