import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { NativeLNMPReleaseEvidence } from '../native-lnmp'

export function nativeLNMPReleaseFields(evidence: NativeLNMPReleaseEvidence): DetailField[] {
  if (evidence.units_withdrawn) {
    return [
      [translate('native_lnmp_receipt.withdrawal_version'), <bdi>{evidence.version}</bdi>],
      [translate('native_lnmp_receipt.withdrawal_artifact'), <code>{evidence.artifact_sha256}</code>],
      [translate('native_lnmp_receipt.withdrawal_baseline'), <code>{evidence.runtime_sha256}</code>],
      [translate('native_lnmp_receipt.withdrawal'), evidence.observation_only ?
        translate('native_lnmp_receipt.withdrawal_observed') : translate('native_lnmp_receipt.withdrawal_executed')],
    ]
  }
  const fields: DetailField[] = [
    [translate('native_lnmp_receipt.active_version'), <bdi>{evidence.version}</bdi>],
    [translate('native_lnmp_receipt.active_artifact'), <code>{evidence.artifact_sha256}</code>],
    [translate('native_lnmp_receipt.runtime'), <code>{evidence.runtime_sha256}</code>],
    [translate('native_lnmp_receipt.verification'), evidence.observation_only
      ? translate('native_lnmp_receipt.observed') : translate('native_lnmp_receipt.executed')],
  ]
  if (evidence.nginx_revision) {
    fields.push([translate('native_lnmp_receipt.nginx_revision'), <code>{evidence.nginx_revision}</code>])
  }
  return fields
}
