import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function cacheBackupFields(operation: OperationDetail): DetailField[] {
  const recovery = operation.cache_recovery_intent
  if (recovery) return [
    [recovery.backup_operation_id ? translate('ui.cache_recovery_backup_operation') : translate('ui.backup_id'), recovery.backup_operation_id || recovery.backup_id],
    [translate('ui.instance_name'), recovery.name],
    [translate('ui.cache_recovery_vpc'), recovery.vpc_id], [translate('ui.cache_recovery_subnet'), recovery.subnet_id],
    ...(recovery.security_group_id ? [[translate('ui.cache_recovery_group'), recovery.security_group_id] as const] : []),
    [translate('ui.availability_zone'), recovery.zone],
    [translate('ui.cache_recovery_target'), recovery.target_id || recovery.destination_id],
    ...(recovery.destination_revision ? [[translate('ui.cache_recovery_destination_revision'), recovery.destination_revision.toString()] as const] : []),
    ...(recovery.destination_id ? [[translate('ui.cache_recovery_destination_mode'), recovery.destination_mode === 'cluster'
      ? translate('ui.cache_recovery_huawei_cluster') : recovery.destination_mode === 'proxy'
        ? translate('ui.cache_recovery_huawei_proxy') : translate('ui.cache_recovery_huawei_ha')] as const] : []),
    ...(recovery.destination_mode === 'proxy' ? [[translate('ui.cache_recovery_huawei_multi_db'), recovery.proxy_multi_db
      ? translate('ui.enabled') : translate('ui.disabled')] as const] : []),
  ]
  const intent = operation.cache_backup_intent
  if (!intent) return []
  return [
    [translate('ui.cache_backup_submit_title'), translate('ui.cache_backup_rdb_format')],
    [translate('ui.backup_id'), intent.backup_id],
    ...(intent.provider_job_ids?.length ? [[translate('ui.cache_backup_job_ids'), intent.provider_job_ids.join(', ')] as const] : []),
    ...(intent.backup_file_ids?.length ? [[translate('ui.cache_backup_file_ids'), intent.backup_file_ids.join(', ')] as const] : []),
  ]
}
