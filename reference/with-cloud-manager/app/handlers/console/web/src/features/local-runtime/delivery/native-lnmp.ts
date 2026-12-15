import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const changed = z.literal(true).optional()
const configDiff = z.strictObject({
  document_root: changed,
  configuration_directory: changed,
  nginx_configuration: changed,
  php_fpm_configuration: changed,
  mysql_configuration: changed,
  nginx_unit: changed,
  php_fpm_unit: changed,
  mysql_unit: changed,
  access_log: changed,
  nginx_binary: changed,
  php_binary: changed,
  mysql_binary: changed,
  php_ini: changed,
}).refine((value) => Object.values(value).some(Boolean))
export type NativeLNMPConfigDiff = z.infer<typeof configDiff>

export const nativeLNMPManifest = z.strictObject({
  host_sha256: digest,
  candidate_sha256: digest,
  current_sha256: digest.optional(),
  current_version: z.string().min(1).max(128).optional(),
  catalog_generation: digest.optional(),
  config_diff: configDiff.optional(),
  require_readiness_evidence: z.literal(true).optional(),
  require_withdrawal_evidence: z.literal(true).optional(),
  mode: z.enum(['install', 'restart', 'reload']),
}).refine((value) => value.mode === 'install' ?
  !value.current_sha256 && !value.current_version && (!value.require_withdrawal_evidence || value.require_readiness_evidence) :
  Boolean(value.current_sha256 && value.current_version && !value.require_withdrawal_evidence))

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

export const nativeLNMPReleaseEvidence = z.strictObject({
  version: z.string().min(1).max(128),
  artifact_sha256: digest,
  runtime_sha256: digest,
  nginx_revision: digest.optional(),
  observation_only: z.literal(true).optional(),
  units_withdrawn: z.literal(true).optional(),
})
export type NativeLNMPReleaseEvidence = z.infer<typeof nativeLNMPReleaseEvidence>
