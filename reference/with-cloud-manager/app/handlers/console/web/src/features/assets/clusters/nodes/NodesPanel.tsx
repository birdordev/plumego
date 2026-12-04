import type { ReactNode } from 'react'
import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { translate } from '../../../../shared/i18n/runtime'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import { readNodes } from './api'
import { showNodeDrain } from './DrainForm'
import { NodeConditions } from './NodeConditions'
import { nodeSchedulingLabel, showNodeScheduling } from './SchedulingForm'
import type { ClusterNode } from './schema'
import type { NodeCluster } from './view'

function nodeRow(node: ClusterNode, action: ReactNode) {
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
      <NodeConditions conditions={node.conditions} />,
      node.unschedulable ? translate('kubernetes.nodes.unschedulable') : translate('kubernetes.nodes.schedulable'),
      node.kubelet_version ?? '—',
      node.allocatable?.cpu ?? '—',
      node.allocatable?.memory ?? '—',
      node.allocatable?.pods ?? '—',
      node.allocatable?.ephemeral_storage ?? '—',
      ...(action === null ? [] : [action]),
    ],
  }
}

export default function NodesPanel({ base, cluster, signal, canExecute }: {
  base: string; signal: AbortSignal; cluster: NodeCluster; canExecute: boolean
}) {
  const canChange = canExecute && cluster.ownership_revision > 0
  const columns = [
    translate('kubernetes.nodes.name'), translate('ui.status'), translate('kubernetes.nodes.conditions'), translate('kubernetes.nodes.scheduling'),
    translate('kubernetes.nodes.kubelet'), translate('kubernetes.nodes.cpu'), translate('kubernetes.nodes.memory'),
    translate('kubernetes.nodes.pods'), translate('kubernetes.nodes.storage'), ...(canChange ? [translate('ui.operation')] : []),
  ]
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} label={translate('kubernetes.nodes.label')} read={readNodes}>
    {(items, snapshot, usable) => <ConsoleTable columns={columns} rows={items.map((node) => nodeRow(node, canChange
      ? <>
        <button type="button" disabled={!usable || (node.unschedulable && node.ready !== 'True')}
          onClick={() => showNodeScheduling(base, cluster, snapshot, node)}>{nodeSchedulingLabel(!node.unschedulable)}</button>
        {node.unschedulable ? <button type="button" disabled={!usable}
          onClick={() => showNodeDrain(base, cluster, snapshot, node)}>{translate('kubernetes.drain.action')}</button> : null}
      </>
      : null))} />}
  </ClusterSnapshotPanel>
}
