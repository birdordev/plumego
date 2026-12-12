import { z } from 'zod'
import { time } from '@/shared/api/fields'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().min(1).max(128)
const claim = z.strictObject({ cluster_uid: name, namespace: name, claim: name, uid: name })
const recoveryPlan = z.strictObject({
  source: claim, target: claim, name, backup_id: name, new_directory: name,
  manifest_sha256: hash, payload_sha256: hash, payload_bytes: z.number().int().positive(),
  sample: z.string().min(1).max(512), sample_sha256: hash, recovery_point_at: time, failure_at: time,
  max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
})

export const pvcRecoveryEvidence = z.strictObject({
  format_version: z.literal(1), operation_id: name, plan_sha256: hash, target_uid: name,
  payload_sha256: hash, sample_sha256: hash, read_back_at: time,
  observed_rpo_ms: z.number().int().nonnegative(), observed_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
})

export function readPVCRecoveryPlan(raw: string | undefined) {
  if (!raw) return undefined
  try {
    const result = recoveryPlan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
