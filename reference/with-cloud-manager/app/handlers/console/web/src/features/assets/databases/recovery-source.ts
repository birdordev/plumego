import type { z } from 'zod'
import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { recoveryDatabaseNames } from '../../../shared/api/database-recovery'
import type { databaseRestoreWindowsSchema } from './schema'

type Snapshot = z.infer<typeof databaseRestoreWindowsSchema>
export type DatabaseRecoverySource = { kind: 'time'; snapshot: Snapshot } | {
  kind: 'backup'; id: string; observedAt: string; readyReplicaRegions?: readonly string[]
}
export type ExistingSQLServerRecoverySource = DatabaseRecoverySource | {
  kind: 'file'; group: string; observedAt: string; readyReplicaRegions?: readonly string[]
}

export function restoreSQLServerSource(source: ExistingSQLServerRecoverySource, data: FormData) {
  if (source.kind !== 'file') return restoreSource(source, data, '1')
  const id = formText(data, 'backup_file_id').trim()
  if (!/^[1-9][0-9]{0,18}$/.test(id) || BigInt(id) > 9223372036854775807n) {
    throw new Error(translate('ui.sqlserver_recovery_invalid_file_id'))
  }
  const names = recoveryDatabaseNames.safeParse([formText(data, 'database_names').trim()])
  if (!names.success) throw new Error(translate('ui.sqlserver_recovery_invalid_names'))
  return { observed_at: source.observedAt, backup_id: source.group, backup_file_id: id, database_names: names.data }
}

export function restoreSource(source: DatabaseRecoverySource, data: FormData, timeStep: string) {
  if (source.kind === 'backup') return { observed_at: source.observedAt, backup_id: source.id }
  const time = Date.parse(formText(data, 'time') + 'Z')
  if (timeStep === '1' && Number.isFinite(time) && time % 1000 !== 0) {
    throw new Error(translate('ui.the_return_time_of_the_cloud_manufacturer_must_be_precise_to_the'))
  }
  if (!source.snapshot.windows.some((window) => time >= Date.parse(window.start_at) && time <= Date.parse(window.end_at))) {
    throw new Error(translate('ui.the_recovery_period_must_be_within_the_recoverable_period_provide'))
  }
  return { observed_at: source.snapshot.observed_at, restore_time: new Date(time).toISOString() }
}
