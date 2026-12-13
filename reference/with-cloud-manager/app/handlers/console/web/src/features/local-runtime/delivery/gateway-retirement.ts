import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().min(1).max(128)
const domain = z.string().regex(/^[a-z0-9.-]+$/u).max(253)

const retirement = z.strictObject({
  application: name, release: name, domains: z.array(domain).min(1).max(24),
  recovery_point: name, recovery_sha256: digest, protect_until: time, reclaim_runtime: z.boolean(), catalog_generation: digest.optional(),
  native_invocation_sha256: z.tuple([digest, digest, digest]).optional(),
  native_reclaim_tree_sha256: digest.optional(),
}).refine(({ domains, native_invocation_sha256, native_reclaim_tree_sha256, reclaim_runtime }) =>
  new Set(domains).size === domains.length && !(native_invocation_sha256 && reclaim_runtime) &&
  (!native_reclaim_tree_sha256 || Boolean(native_invocation_sha256)))

export function readGatewayRetirement(raw: string | undefined) {
  if (!raw || raw.length > 8192) return undefined
  try {
    const result = retirement.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
