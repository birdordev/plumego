import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { formatNumber } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import { BackupSnapshotPanel } from '../backups/BackupSnapshotPanel'
import { BackupReplicaStatuses } from './BackupReplicaStatuses'
import type { Asset } from '../types'
import { showDatabaseRecovery } from './recovery'
import { recoveryPlacement } from './recovery-placement'
import { showExistingSQLServerRecovery, supportsExistingSQLServerRecovery } from './existing-sqlserver-recovery'
import { databaseBackupPageSchema, type DatabaseBackupPage } from './schema'

const kinds = { full: translate('ui.full'), incremental: translate('ui.incremental'), fragment: translate('ui.variance'), unknown: translate('ui.not_provided') }
const modes = { automatic: translate('ui.auto'), manual: translate('ui.manual'), unknown: translate('ui.not_provided') }
const statuses = { ready: translate('ui.completed'), pending: translate('ui.processing'), failed: translate('ui.failed'), deleting: translate('ui.deleting'), unknown: translate('ui.unknown') }
const scopes = { instance: translate('ui.database_backup_scope_instance'), database_set: translate('ui.database_backup_scope_database_set') }
const formats = { package: translate('ui.database_backup_format_package'), per_database: translate('ui.database_backup_format_per_database') }
const read = (target: string, signal: AbortSignal) => request(target, { signal }, databaseBackupPageSchema)
type RecoverBackup = (id: string, observedAt: string, readyReplicaRegions: string[]) => void

export default function DatabaseBackupsPanel({ target, asset, canExecute, signal }: { target: string; asset: Asset; canExecute: boolean; signal: AbortSignal }) {
  const editable = canExecute && asset.ownership_revision > 0
  const placement = editable ? recoveryPlacement(asset) : undefined
  let recover: RecoverBackup | undefined
  let recoverFile: RecoverBackup | undefined
  if (placement) {
    recover = (id, observedAt) => showDatabaseRecovery(asset, { kind: 'backup', id, observedAt }, placement)
  } else if (editable && supportsExistingSQLServerRecovery(asset)) {
    recover = (id, observedAt, readyReplicaRegions) =>
      showExistingSQLServerRecovery(asset, { kind: 'backup', id, observedAt, readyReplicaRegions })
    recoverFile = (group, observedAt, readyReplicaRegions) =>
      showExistingSQLServerRecovery(asset, { kind: 'file', group, observedAt, readyReplicaRegions })
  }
  return <BackupSnapshotPanel target={target} name={asset.name} signal={signal} nameLabel={translate('ui.instances_of_databases')}
    read={read} renderRecords={(page) => renderDatabaseBackups(page, recover, recoverFile)} />
}

function readyReplicaRegions(backup: DatabaseBackupPage['backups'][number]) {
  return backup.replicas?.filter((replica) => replica.status === 'ready').map((replica) => replica.region) ?? []
}

function renderDatabaseBackups(page: DatabaseBackupPage, recover?: RecoverBackup, recoverFile?: RecoverBackup) {
  const showScope = page.backups.some((backup) => backup.scope !== undefined)
  const showFormat = page.backups.some((backup) => backup.format !== undefined)
  const showReplicas = page.backups.some((backup) => backup.replicas?.length)
  const columns = [translate('ui.backup_id'), translate('ui.type')]
  if (showScope) columns.push(translate('ui.database_backup_scope'))
  if (showFormat) columns.push(translate('ui.database_backup_format'))
  columns.push(translate('ui.modalities'), translate('ui.status'), translate('ui.start_time'), translate('ui.end_time_f5027644'), translate('ui.size'))
  if (showReplicas) columns.push(translate('ui.database_backup_replicas'))
  if (recover || recoverFile) columns.push(translate('ui.actions'))
  return <ConsoleTable columns={columns}
      rows={page.backups.map((backup) => ({
        key: backup.id,
        cells: [backup.id, kinds[backup.kind],
          ...(showScope ? [backup.scope && scopes[backup.scope]] : []),
          ...(showFormat ? [backup.format && formats[backup.format]] : []),
          modes[backup.mode], statuses[backup.status],
          timestamp(backup.started_at), backup.ended_at ? timestamp(backup.ended_at) : undefined,
          backup.size_bytes === undefined ? undefined : formatNumber(BigInt(backup.size_bytes)) + ' B',
          ...(showReplicas ? [backup.replicas?.length ? <BackupReplicaStatuses replicas={backup.replicas} /> : undefined] : []),
          ...(recover || recoverFile ? [recover && backup.recovery_eligible && backup.kind === 'full' && backup.status === 'ready' && backup.ended_at
            ? <button type="button" onClick={() => recover(backup.id, page.observed_at, readyReplicaRegions(backup))}>
              {translate('ui.database_recover_backup')}
            </button>
            : recoverFile && backup.file_recovery_eligible
              ? <button type="button" onClick={() => recoverFile(backup.id, page.observed_at, readyReplicaRegions(backup))}>
                {translate('ui.sqlserver_recovery_use_file')}
              </button>
              : undefined] : [])],
      }))} />
}
