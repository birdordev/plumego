import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function databaseBackupFields(operation: OperationDetail): DetailField[] {
  const intent = operation.database_backup_intent
  if (!intent) return []
  const fields: DetailField[] = [
    [translate('ui.database_manual_backup_engine'), intent.engine === 'mysql' ? 'MySQL' : 'PostgreSQL'],
  ]
  if (intent.name) fields.push([translate('ui.database_manual_backup_name'), intent.name])
  if (intent.provider_job_id) fields.push([translate('ui.database_manual_backup_job'), intent.provider_job_id])
  if (intent.backup_method) fields.push([translate('ui.database_manual_backup_method'), intent.backup_method === 'Physical'
    ? translate('ui.database_manual_backup_physical') : translate('ui.database_manual_backup_snapshot')])
  if (intent.backup_id) fields.push([translate('ui.backup_id'), intent.backup_id])
  return fields
}
