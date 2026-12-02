import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

const engineNames = { mysql: 'MySQL', postgresql: 'PostgreSQL', sqlserver: 'SQL Server' } as const
const methodLabels = {
  Physical: () => translate('ui.database_manual_backup_physical'),
  Snapshot: () => translate('ui.database_manual_backup_snapshot'),
  Logical: () => translate('ui.database_manual_backup_logical'),
  Instance: () => translate('ui.database_manual_backup_instance'),
}

export function databaseBackupFields(operation: OperationDetail): DetailField[] {
  const intent = operation.database_backup_intent
  if (!intent) return []
  const fields: DetailField[] = [
    [translate('ui.database_manual_backup_engine'), engineNames[intent.engine]],
  ]
  if (intent.name) fields.push([translate('ui.database_manual_backup_name'), intent.name])
  if (intent.provider_job_id) fields.push([translate('ui.database_manual_backup_job'), intent.provider_job_id])
  if (intent.provider_backup_id && !intent.backup_id) fields.push([translate('ui.database_manual_backup_receipt_id'), intent.provider_backup_id])
  if (intent.backup_method) fields.push([translate('ui.database_manual_backup_method'), methodLabels[intent.backup_method]()])
  if (intent.backup_id) fields.push([translate('ui.backup_id'), intent.backup_id])
  return fields
}
