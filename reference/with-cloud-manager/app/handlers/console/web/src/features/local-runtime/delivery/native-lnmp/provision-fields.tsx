import type { DetailField } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { nativeLNMPReleaseFields } from './NativeLNMPReleaseFields'
import { nativeLNMPPackageFields } from './package-fields'
import type { nativeLNMPProvisionEvidence, readNativeLNMPProvisionPlan } from './provision-schema'

export function nativeLNMPProvisionFields(plan: NonNullable<ReturnType<typeof readNativeLNMPProvisionPlan>>): DetailField[] {
  return [
    ...nativeLNMPPackageFields(plan.packages),
    [translate('delivery.pitr_database'), plan.database.database],
    [translate('delivery.lnmp_database_user'), plan.database.user],
    [translate('delivery.lnmp_database_target'), <code>{plan.database.target_sha256}</code>],
    [translate('native_lnmp_receipt.active_artifact'), <code>{plan.release_artifact_sha256}</code>],
  ]
}

export function nativeLNMPProvisionReceiptFields(proof: ReturnType<typeof nativeLNMPProvisionEvidence.parse>): DetailField[] {
  return [
    [translate('delivery.lnmp_database_identity'), <code>{proof.database.mysql_server_sha256}</code>],
    [translate('delivery.lnmp_provision_directory'), <code>{proof.database.directory_sha256}</code>],
    ...nativeLNMPReleaseFields(proof.release),
  ]
}
