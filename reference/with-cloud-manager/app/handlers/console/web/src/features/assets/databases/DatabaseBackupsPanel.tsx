import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { formatNumber } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import { BackupSnapshotPanel } from '../backups/BackupSnapshotPanel'
import { databaseBackupPageSchema, type DatabaseBackupPage } from './schema'

const kinds = { full: translate('ui.full'), incremental: translate('ui.incremental'), fragment: translate('ui.variance'), unknown: translate('ui.not_provided') }
const modes = { automatic: translate('ui.auto'), manual: translate('ui.manual'), unknown: translate('ui.not_provided') }
const statuses = { ready: translate('ui.completed'), pending: translate('ui.processing'), failed: translate('ui.failed'), deleting: translate('ui.deleting'), unknown: translate('ui.unknown') }
const read = (target: string, signal: AbortSignal) => request(target, { signal }, databaseBackupPageSchema)

export default function DatabaseBackupsPanel(props: { target: string; name: string; signal: AbortSignal }) {
  return <BackupSnapshotPanel {...props} nameLabel={translate('ui.instances_of_databases')} read={read} renderRecords={renderDatabaseBackups} />
}

function renderDatabaseBackups(page: DatabaseBackupPage) {
  return <ConsoleTable columns={[translate('ui.backup_id'), translate('ui.type'), translate('ui.modalities'), translate('ui.status'), translate('ui.start_time'), translate('ui.end_time_f5027644'), translate('ui.size')]}
      rows={page.backups.map((backup) => ({
        key: backup.id,
        cells: [backup.id, kinds[backup.kind], modes[backup.mode], statuses[backup.status],
          timestamp(backup.started_at), backup.ended_at ? timestamp(backup.ended_at) : undefined,
          backup.size_bytes === undefined ? undefined : formatNumber(BigInt(backup.size_bytes)) + ' B'],
      }))} />
}
