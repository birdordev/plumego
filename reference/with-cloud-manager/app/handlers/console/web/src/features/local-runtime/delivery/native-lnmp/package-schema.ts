import { z } from 'zod'

const hash = z.string().regex(/^[a-f0-9]{64}$/u)

export const nativeLNMPPackageTargets = z.record(hash, z.strictObject({
  host_sha256: hash,
  generation: hash,
})).refine((targets) => Object.entries(targets).length <= 1 &&
  Object.entries(targets).every(([key, target]) => key === target.host_sha256))

export const nativeLNMPPackagePlan = z.strictObject({
  sha256: hash,
  host_sha256: hash,
  host_boot_sha256: hash,
  policy_rc_sha256: hash,
  packages: z.record(z.string().min(1).max(128), z.string().min(1).max(144))
    .refine((packages) => Object.keys(packages).length >= 4 && Object.keys(packages).length <= 12),
  changes: z.array(z.string().regex(/^(?:Inst|Conf) [^\r\n]+$/u)),
  installed: z.boolean(),
}).refine((plan) => plan.installed === (plan.changes.length === 0))

export function readNativeLNMPPackagePlan(raw?: string) {
  if (!raw || raw.length > 65536) return undefined
  try {
    const result = nativeLNMPPackagePlan.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
