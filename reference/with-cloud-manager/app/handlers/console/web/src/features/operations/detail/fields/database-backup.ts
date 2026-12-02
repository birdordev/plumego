import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function databaseBackupFields(operation: OperationDetail): DetailField[] {
  const intent = operation.database_backup_intent
  return intent ? [
    [translate('ui.database_manual_backup_engine'), intent.engine === 'mysql' ? 'MySQL' : 'PostgreSQL'],
    [translate('ui.database_manual_backup_name'), intent.name],
    [translate('ui.backup_id'), intent.backup_id],
  ] : []
}
