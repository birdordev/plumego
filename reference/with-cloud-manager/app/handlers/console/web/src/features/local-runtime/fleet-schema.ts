import { z } from 'zod'
import { time } from '@/shared/api/fields'

const layer = z.enum(['api', 'power', 'hardware', 'host', 'service', 'node', 'etcd'])
const state = z.enum(['ready', 'not_ready', 'unknown', 'on', 'off', 'ok', 'warning', 'critical',
  'reachable', 'unreachable', 'active', 'inactive', 'failed', 'activating', 'deactivating', 'cordoned', 'identity_mismatch'])
const metric = z.number().int().nonnegative().max(Number.MAX_SAFE_INTEGER)

export const fleetSample = z.object({
  observed_at: time,
  api_ready: z.boolean().optional(),
  api_latency_ms: metric.optional(),
  pod_connector: z.string().optional(),
  rack: z.string().optional(),
  system_uuid: z.string().optional(),
  node_uid: z.string().optional(),
  role: z.enum(['server', 'agent']).optional(),
  host: state.optional(),
  service: state.optional(),
  node: state.optional(),
  power: state.optional(),
  hardware: state.optional(),
  etcd: z.boolean().optional(),
  metrics: z.record(z.string(), metric).optional(),
  timeline: z.array(z.object({ at: time, layer, state })).max(8).optional(),
})

export type FleetSample = z.infer<typeof fleetSample>
export type FleetLayer = z.infer<typeof layer>
export type FleetState = z.infer<typeof state>
