import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import type { ClusterAsset } from '../snapshot'
import { readNodes } from './api'
import type { ClusterNode } from './schema'

function nodeRow(node: ClusterNode) {
  const readiness = {
    True: translate('kubernetes.nodes.ready'),
    False: translate('kubernetes.nodes.not_ready'),
    Unknown: translate('kubernetes.nodes.unknown'),
  }
  return {
    key: node.uid,
    cells: [
      <>{node.name}<span className="minor">{node.uid}</span></>,
      readiness[node.ready],
      node.unschedulable ? translate('kubernetes.nodes.unschedulable') : translate('kubernetes.nodes.schedulable'),
      node.kubelet_version ?? '—',
      node.allocatable?.cpu ?? '—',
      node.allocatable?.memory ?? '—',
      node.allocatable?.pods ?? '—',
      node.allocatable?.ephemeral_storage ?? '—',
    ],
  }
}

export default function NodesPanel({ base, cluster, signal }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  const columns = [
    translate('kubernetes.nodes.name'), translate('ui.status'), translate('kubernetes.nodes.scheduling'),
    translate('kubernetes.nodes.kubelet'), translate('kubernetes.nodes.cpu'), translate('kubernetes.nodes.memory'),
    translate('kubernetes.nodes.pods'), translate('kubernetes.nodes.storage'),
  ]
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} label={translate('kubernetes.nodes.label')} read={readNodes}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(nodeRow)} />}
  </ClusterSnapshotPanel>
}
