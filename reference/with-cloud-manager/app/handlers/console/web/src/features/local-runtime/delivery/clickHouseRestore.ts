import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const label = z.string().regex(/^[0-9a-zA-Z][0-9a-zA-Z._-]{0,127}$/u)
const object = z.string().regex(/^[a-z][a-z0-9_]{0,62}(\.[a-z][a-z0-9_]{0,62})?$/u)
const prefix = z.string().regex(/^[a-f0-9]{12}$/u)
const shard = z.strictObject({ mode: z.enum(['full', 'incremental']), target: prefix, artifact: prefix })
const approval = z.strictObject({
  name: label, recovery_point: label, source: object, destination: object, binding_sha256: digest, manifest_sha256: digest,
  window_start: time, window_end: time, failure_at: time, max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
  shards: z.array(shard).min(1).max(32),
  catalog_generation: digest.optional(),
})

export const clickHouseRestoreEvidence = z.strictObject({
  format_version: z.literal(1), operation_id: label, plan_sha256: digest, manifest_sha256: digest,
  verified_shards: z.number().int().min(1).max(32), read_back_at: time,
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
})

export function readClickHouseRestorePlan(raw: string | undefined) {
  if (!raw) return undefined
  try {
    const result = approval.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
