import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function cacheBackupFields(operation: OperationDetail): DetailField[] {
  const intent = operation.cache_backup_intent
  if (!intent) return []
  return [
    [translate('ui.cache_backup_submit_title'), translate('ui.cache_backup_rdb_format')],
    [translate('ui.backup_id'), intent.backup_id],
    ...(intent.provider_job_ids?.length ? [[translate('ui.cache_backup_job_ids'), intent.provider_job_ids.join(', ')] as const] : []),
    ...(intent.backup_file_ids?.length ? [[translate('ui.cache_backup_file_ids'), intent.backup_file_ids.join(', ')] as const] : []),
  ]
}
