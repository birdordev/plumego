import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { formatNumber } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import { BackupSnapshotPanel } from '../backups/BackupSnapshotPanel'
import { cacheBackupPageSchema, type CacheBackupPage } from './schema'

const scopes = {
  instance: translate('ui.cache_backup_instance_scope'), node: translate('ui.cache_backup_node_scope'), cluster: translate('ui.cache_backup_cluster_scope'),
}
const modes = {
  automatic: translate('ui.auto'), manual: translate('ui.manual'),
  configuration: translate('ui.cache_backup_configuration_mode'), unknown: translate('ui.not_provided'),
}
const statuses = {
  ready: translate('ui.completed'), pending: translate('ui.processing'), failed: translate('ui.failed'),
  expired: translate('ui.expiry'), deleted: translate('ui.cache_backup_deleted'), locked: translate('ui.cache_backup_locked'),
  exporting: translate('ui.cache_backup_exporting'), unknown: translate('ui.unknown'),
}
const read = (target: string, signal: AbortSignal) => request(target, { signal }, cacheBackupPageSchema)

export default function CacheBackupsPanel(props: { target: string; name: string; signal: AbortSignal; onRecover?: (id: string) => void }) {
  return <BackupSnapshotPanel {...props} nameLabel={translate('ui.cache_backup_instance_scope')} read={read}
    renderRecords={(page) => renderCacheBackups(page, props.onRecover)} />
}

function renderCacheBackups(page: CacheBackupPage, onRecover?: (id: string) => void) {
  return <ConsoleTable columns={[
    translate('ui.backup_id'), translate('ui.cache_backup_scope'), translate('ui.modalities'), translate('ui.status'),
    translate('ui.start_time'), translate('ui.end_time_f5027644'), translate('ui.cache_backup_expires_at'),
    translate('ui.size'), translate('ui.cache_backup_restore_eligibility'), ...(onRecover ? [translate('ui.actions')] : []),
  ]} rows={page.backups.map((backup) => ({
    key: backup.id,
    cells: [backup.id, scopes[backup.scope], modes[backup.mode], statuses[backup.status], timestamp(backup.started_at),
      backup.ended_at ? timestamp(backup.ended_at) : undefined, backup.expires_at ? timestamp(backup.expires_at) : undefined,
      backup.size_bytes === undefined ? undefined : formatNumber(BigInt(backup.size_bytes)) + ' B',
      backup.restorable === undefined ? translate('ui.not_provided') : backup.restorable
        ? translate('ui.cache_backup_restore_eligible') : translate('ui.cache_backup_restore_ineligible'),
      ...(onRecover ? [selectableBackup(backup) && <button type="button" onClick={() => onRecover(backup.id)}>
        {translate('ui.cache_recovery_use_backup')}
      </button>] : [])],
  }))} />
}

function selectableBackup(backup: CacheBackupPage['backups'][number]) {
  return backup.scope !== 'node' && backup.status === 'ready' && backup.restorable !== false &&
    (backup.mode === 'manual' || backup.mode === 'automatic') &&
    (!backup.expires_at || Date.parse(backup.expires_at) > Date.now())
}
