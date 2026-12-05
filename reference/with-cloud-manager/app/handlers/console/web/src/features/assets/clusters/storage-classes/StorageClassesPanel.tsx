import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { clusterSnapshotReader, type ClusterAsset } from '../snapshot'
import { storageClassPageSchema, type ClusterStorageClass } from './schema'

const readClasses = clusterSnapshotReader('storage-classes', storageClassPageSchema)
const columns = [
  translate('ui.name'), translate('kubernetes.storage_classes.provisioner'), translate('kubernetes.storage_classes.default'),
  translate('kubernetes.storage_classes.reclaim'), translate('kubernetes.storage_classes.binding'),
  translate('kubernetes.storage_classes.expansion'), translate('kubernetes.storage_classes.topology'),
]
const reclaimLabels = {
  Delete: translate('kubernetes.storage_classes.reclaim_delete'),
  Retain: translate('kubernetes.storage_classes.reclaim_retain'),
  unspecified: translate('kubernetes.storage_classes.reclaim_unspecified'),
}
const bindingLabels = {
  Immediate: translate('kubernetes.storage_classes.binding_immediate'),
  WaitForFirstConsumer: translate('kubernetes.storage_classes.binding_wait'),
}

function storageClassRow(item: ClusterStorageClass) {
  return { key: item.uid, cells: [item.name, item.provisioner,
    item.default ? translate('kubernetes.storage_classes.is_default') : '—',
    reclaimLabels[item.reclaim_policy], bindingLabels[item.volume_binding_mode],
    item.allow_expansion ? translate('kubernetes.storage_classes.allowed') : translate('kubernetes.storage_classes.disallowed'),
    item.topology_limited ? translate('kubernetes.storage_classes.restricted') : '—',
  ] }
}

export default function StorageClassesPanel({ base, signal, cluster }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} read={readClasses} label={translate('kubernetes.storage_classes.title')}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(storageClassRow)} />}
  </ClusterSnapshotPanel>
}
