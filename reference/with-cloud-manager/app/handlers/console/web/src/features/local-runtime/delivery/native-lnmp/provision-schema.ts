import { z } from 'zod'
import { nativeLNMPReleaseEvidence } from '../native-lnmp'
import { nativeLNMPDatabaseEvidence, nativeLNMPDatabasePlan } from './database-schema'
import { nativeLNMPPackagePlan } from './package-schema'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)
const identity = z.strictObject({ site: z.string().min(1).max(63), version: z.string().min(1).max(128) })
const provisionPlan = identity.extend({
  packages: nativeLNMPPackagePlan,
  database: nativeLNMPDatabasePlan,
  release_artifact_sha256: hash,
  provision_binding_sha256: hash,
  sha256: hash,
}).refine((plan) => plan.site === plan.database.site && plan.packages.host_sha256 === plan.database.host_sha256 &&
  plan.packages.host_boot_sha256 === plan.database.host_boot_sha256)

export const nativeLNMPProvisionTargets = z.record(hash, identity.extend({ identity: hash, generation: hash }))
  .refine((targets) => Object.keys(targets).length <= 16 &&
    Object.entries(targets).every(([key, target]) => key === target.identity))

export const nativeLNMPProvisionEvidence = z.strictObject({
  database: nativeLNMPDatabaseEvidence,
  release: nativeLNMPReleaseEvidence,
}).refine((receipt) => !receipt.release.units_withdrawn && /^lnmp-[a-f0-9]{48}$/u.test(receipt.database.operation_id))

export function readNativeLNMPProvisionPlan(raw?: string) {
  if (!raw || raw.length > 65536) return undefined
  try {
    const result = provisionPlan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
