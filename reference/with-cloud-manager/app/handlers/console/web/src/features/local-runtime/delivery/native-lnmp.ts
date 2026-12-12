import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
export const nativeLNMPManifest = z.strictObject({
  host_sha256: digest,
  candidate_sha256: digest,
  current_sha256: digest.optional(),
  current_version: z.string().min(1).max(128).optional(),
  catalog_generation: digest.optional(),
  mode: z.enum(['install', 'restart', 'reload']),
}).refine((value) => value.mode === 'install' ?
  !value.current_sha256 && !value.current_version : Boolean(value.current_sha256 && value.current_version))

export function readNativeLNMPApproval(raw: string | undefined) {
  if (!raw || raw.length > 2048) return undefined
  try {
    const result = nativeLNMPManifest.safeParse(JSON.parse(raw))
    return result.success ? result.data : undefined
  } catch {
    return undefined
  }
}

export function nativeLNMPModeLabel(mode: z.infer<typeof nativeLNMPManifest>['mode']) {
  return {
    install: translate('delivery.lnmp_install'),
    restart: translate('delivery.lnmp_restart'),
    reload: translate('delivery.lnmp_reload'),
  }[mode]
}
