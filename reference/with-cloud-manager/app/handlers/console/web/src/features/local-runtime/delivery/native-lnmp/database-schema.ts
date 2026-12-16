import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
export const nativeLNMPDatabasePlan = z.strictObject({
  site: z.string().min(1).max(63),
  database: z.string().min(1).max(64),
  user: z.string().min(1).max(64),
  host_sha256: hash,
  host_boot_sha256: hash,
  target_sha256: hash,
  binding_sha256: hash,
  sha256: hash,
})

export const nativeLNMPDatabaseTargets = z.record(hash, nativeLNMPDatabasePlan.extend({ generation: hash }))
  .refine((targets) => Object.entries(targets).length <= 16 &&
    Object.entries(targets).every(([key, target]) => key === target.target_sha256 && target.generation === target.sha256))

export const nativeLNMPDatabaseEvidence = z.strictObject({
  format_version: z.literal(1),
  operation_id: z.string().min(1).max(128),
  plan_sha256: hash,
  directory_sha256: hash,
  mysql_server_sha256: hash,
})

export function readNativeLNMPDatabasePlan(raw?: string) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = nativeLNMPDatabasePlan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
