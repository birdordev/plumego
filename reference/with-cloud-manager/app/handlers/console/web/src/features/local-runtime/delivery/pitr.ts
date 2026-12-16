import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().regex(/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/u)
const plan = z.strictObject({
  name, database: name, target: name, binding_sha256: digest, manifest_sha256: digest, wal_sha256: digest, sample_sha256: digest,
  recover_until: time, failure_at: time, max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
  catalog_generation: digest.optional(),
})
const mysqlPlan = z.strictObject({
  name, database: name, target: name, binding_sha256: digest, dump_sha256: digest, logs_sha256: digest, sample_sha256: digest,
  stop_log: z.string().regex(/^[a-zA-Z0-9_-]{1,60}\.[0-9]{6}$/u),
  stop_position: z.number().int().min(31).max(0xffffffff),
  last_commit_at: time, failure_at: time, max_rpo_ms: z.number().int().nonnegative(), max_rto_ms: z.number().int().positive(),
  catalog_generation: digest.optional(),
})

const catalogTarget = z.strictObject({ name, database: name, target: name, generation: digest })
export const pitrTargets = z.record(digest, z.discriminatedUnion('engine', [
  catalogTarget.extend({ engine: z.literal('postgresql'), recovery_point: time }),
  catalogTarget.extend({ engine: z.literal('mysql') }),
])).refine((entries) => Object.keys(entries).length <= 16)

export const pitrEvidence = z.strictObject({
  format_version: z.literal(1), operation_id: name, plan_sha256: digest, sample_sha256: digest, seal_sha256: digest,
  last_commit_at: time, read_back_at: time, observed_rpo_ms: z.number().int().nonnegative(),
  observed_rto_ms: z.number().int().positive(), objectives_met: z.boolean(),
})

export const postgresPITREvidence = pitrEvidence.extend({ format_version: z.union([z.literal(1), z.literal(2)]) })

export function readPostgresPITRPlan(raw: string | undefined) {
  if (!raw) return undefined
  try {
    const result = plan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function readMySQLPITRPlan(raw: string | undefined) {
  if (!raw) return undefined
  try {
    const result = mysqlPlan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
