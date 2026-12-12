import { z } from 'zod'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const manifest = z.strictObject({
  host_sha256: digest,
  candidate_sha256: digest,
  current_sha256: digest.optional(),
  current_version: z.string().min(1).max(128).optional(),
  mode: z.enum(['install', 'restart', 'reload']),
}).refine((value) => value.mode === 'install' ?
  !value.current_sha256 && !value.current_version : Boolean(value.current_sha256 && value.current_version))

export function readNativeLNMPApproval(raw: string | undefined) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = manifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}
