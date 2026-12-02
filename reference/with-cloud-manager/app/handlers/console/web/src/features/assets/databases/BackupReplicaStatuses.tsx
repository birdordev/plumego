import { translate } from '../../../shared/i18n/runtime'
import type { DatabaseBackupReplica } from './schema'

const statusLabels = {
  pending: translate('ui.database_backup_replica_pending'),
  syncing: translate('ui.database_backup_replica_syncing'),
  ready: translate('ui.completed'),
  failed: translate('ui.failed'),
  unknown: translate('ui.unknown'),
}

export function BackupReplicaStatuses({ replicas }: { replicas: readonly DatabaseBackupReplica[] }) {
  return <ul>{replicas.map(({ region, status }) => (
    <li key={region}>{translate('ui.database_backup_replica_label', region, statusLabels[status])}</li>
  ))}</ul>
}
