import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const label = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/u)
const uint = z.string().regex(/^(0|[1-9][0-9]{0,19})$/u)
const replica = z.strictObject({ replica: label, container_id: digest })
const shard = z.strictObject({
  keeper: label, path: z.string().regex(/^(\/[a-zA-Z0-9_-]{1,64}){1,12}$/u),
  endpoints: z.array(z.string().min(3).max(260)).min(1).max(8),
  replicas: z.array(replica).min(1).max(16), rows: uint, checksum: uint,
})
const plan = z.strictObject({
  name: label, database: label, table: label, topology_sha256: digest, shards: z.array(shard).min(1).max(16),
  recovery_point_at: time, failure_at: time, max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
  catalog_generation: digest.optional(),
  restart_read_only_replicas: z.literal(true).optional(),
}).refine(({ shards }) => {
  const ids = shards.flatMap(({ replicas }) => replicas.map(({ container_id }) => container_id))
  return ids.length >= 2 && ids.length <= 16 && new Set(ids).size === ids.length
})

export const keeperEvidence = z.strictObject({
  format_version: z.literal(1), operation_id: label, plan_sha256: digest, topology_sha256: digest,
  healthy_replicas: z.number().int().min(2).max(16), read_back_at: time,
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
})

export function readKeeperPlan(raw: string | undefined) {
  if (!raw) return undefined
  try {
    const result = plan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
