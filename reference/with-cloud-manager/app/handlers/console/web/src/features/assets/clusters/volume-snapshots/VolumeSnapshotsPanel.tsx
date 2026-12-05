import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { volumeSnapshotPageSchema, type ClusterVolumeSnapshot } from './schema'

const readSnapshots = clusterSnapshotReader('volume-snapshots', volumeSnapshotPageSchema)
const columns = [
  translate('ui.name'), translate('ui.namespace'), translate('kubernetes.volume_snapshots.claim'),
  translate('kubernetes.volume_snapshots.snapshot_class'), translate('ui.status'), translate('kubernetes.volume_snapshots.restore_size'),
  translate('kubernetes.volume_snapshots.content'), translate('kubernetes.volume_snapshots.driver'), translate('kubernetes.volume_snapshots.deletion_policy'),
]
const stateLabels = {
  pending: translate('kubernetes.volume_snapshots.pending'),
  ready: translate('kubernetes.volume_snapshots.ready'),
  error: translate('kubernetes.volume_snapshots.error'),
  deleting: translate('kubernetes.volume_snapshots.deleting'),
  binding_unverified: translate('kubernetes.volume_snapshots.binding_unverified'),
}
const policies = {
  Delete: translate('kubernetes.volume_snapshots.policy_delete'),
  Retain: translate('kubernetes.volume_snapshots.policy_retain'),
}

function snapshotRow(item: ClusterVolumeSnapshot) {
  return { key: item.uid, cells: [item.name, item.namespace, item.source_claim ?? '—', item.snapshot_class ?? '—',
    stateLabels[item.state], restoreSizeLabel(item.restore_size), item.content?.name ?? '—', item.content?.driver ?? '—',
    item.content ? policies[item.content.deletion_policy] : '—',
  ] }
}

function restoreSizeLabel(size?: string) {
  if (!size) return '—'
  return /^\d+$/.test(size) ? `${size} B` : size
}

export default function VolumeSnapshotsPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readSnapshots} label={translate('kubernetes.volume_snapshots.title')}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(snapshotRow)} />}
  </ClusterSnapshotPanel>
}
