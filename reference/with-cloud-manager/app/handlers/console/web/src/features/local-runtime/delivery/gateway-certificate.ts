import { z } from 'zod'
import { time } from '@/shared/api/fields'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const manifest = z.strictObject({
  expires_at: time,
  domain: z.string().regex(/^[a-z0-9.-]+$/u).max(253),
  gateway_version: z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u),
  leaf_sha256: digest,
  previous_leaf_sha256: digest.optional(),
  catalog_generation: digest.optional(),
}).refine(({ leaf_sha256, previous_leaf_sha256 }) => leaf_sha256 !== previous_leaf_sha256)

export function readGatewayCertificateManifest(raw: string | undefined) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
