import { databaseEngineName } from '../../../../shared/display/database'
import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function databaseRecoveryFields(operation: OperationDetail): DetailField[] {
  const intent = operation.database_recovery_intent
  if (!intent) return []
  const fields: DetailField[] = [
    [translate('ui.source_database'), intent.source_id],
    ...(intent.engine ? [[translate('ui.database_manual_backup_engine'), databaseEngineName(intent.engine)] as DetailField] : []),
    intent.backup_id ? [translate('ui.backup_id'), intent.backup_id] : [translate('ui.recovery_time'), intent.restore_time],
    [translate('ui.look_at_the_snapshot'), intent.observed_at],
  ]
  if (intent.destination_id) return [...fields,
    ...(intent.destination_region ? [[translate('ui.sqlserver_recovery_target_region'), intent.destination_region] as DetailField] : []),
    ...(intent.backup_file_id ? [[translate('ui.sqlserver_recovery_backup_file'), intent.backup_file_id] as DetailField] : []),
    [translate('ui.target_database'), intent.destination_id],
    [translate('ui.sqlserver_recovery_destination_revision'), intent.destination_revision],
    [translate('ui.sqlserver_recovery_database_names'), intent.database_names?.map((name) => JSON.stringify(name)).join(', ') ??
      translate('ui.sqlserver_recovery_all_databases')],
  ]
  return [
    ...fields, [translate('ui.destination_name'), intent.name], [translate('ui.target_database'), intent.target_id],
    [translate('ui.target_vpc'), intent.vpc_id], [translate('ui.target_subnet'), intent.subnet_id],
    ...(intent.security_group_id ? [[translate('ui.target_security_team'), intent.security_group_id] as DetailField] : []),
    [translate('ui.target_areas_available_and_specifications'), intent.zone + ' / ' + intent.flavor],
    ...(intent.cpu && intent.memory_mib ? [[translate('ui.target_cpu_and_memory'), translate('ui.database_compute_capacity', formatNumber(intent.cpu), formatNumber(intent.memory_mib))] as DetailField] : []),
    [translate('ui.destination_storage'), intent.storage_type + ' / ' + intent.storage_gib + ' GiB'],
  ]
}
