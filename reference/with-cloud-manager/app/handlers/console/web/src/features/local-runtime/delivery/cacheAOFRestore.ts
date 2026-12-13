import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const prefix = z.string().regex(/^[a-f0-9]{12}$/u)
const label = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/u)
const slots = z.number().int().min(0).max(16384)
const shard = z.strictObject({ name: label.max(32), artifact: prefix, slots })

const approval = z.strictObject({
  name: label.max(32), recovery_point: label, engine: z.enum(['redis', 'valkey']), network: prefix.optional(),
  binding_sha256: digest, manifest_sha256: digest, window_start: time, window_end: time, failure_at: time,
  max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(), shards: z.array(shard).min(1).max(32),
  catalog_generation: digest.optional(),
}).refine(({ network, shards }) => network ? shards.length >= 3 && shards.every((item) => item.slots > 0) &&
  new Set(shards.map((item) => item.name)).size === shards.length && shards.reduce((total, item) => total + item.slots, 0) === 16384 :
  shards.length === 1 && shards[0]?.slots === 0)

export const cacheAOFRestoreEvidence = z.strictObject({
  format_version: z.literal(1), operation_id: z.string(), plan_sha256: digest, manifest_sha256: digest, observation_sha256: digest,
  verified_shards: z.number().int().min(1).max(32), verified_slots: z.union([z.literal(0), z.literal(16384)]), read_back_at: time,
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
})

export type CacheAOFRestorePlan = z.infer<typeof approval>

export function readCacheAOFRestorePlan(raw: string | undefined): CacheAOFRestorePlan | undefined {
  if (!raw || raw.length > 3200) return undefined
  try {
    const result = approval.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
