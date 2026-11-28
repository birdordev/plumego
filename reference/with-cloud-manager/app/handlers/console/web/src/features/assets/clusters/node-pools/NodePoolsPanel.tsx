import { translate } from '../../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../../shared/components/ConsoleTable'
import { ClusterSnapshotPanel } from '../ClusterSnapshotPanel'
import type { ClusterAsset } from '../snapshot'
import { readNodePools } from './api'
import type { NodePool } from './schema'

const columns = [translate('ui.node_pool'), translate('ui.type'), translate('ui.status'), translate('ui.current_node'), translate('ui.expectation_nodes'), translate('ui.scalp_scope'), translate('ui.autoscaling')]

function nodePoolRow(pool: NodePool) {
  return {
    key: pool.id,
    cells: [
      <>{pool.name}<span className="minor">{pool.id}</span></>,
      pool.type || '—', pool.status || '—', pool.current_nodes, pool.desired_nodes,
      pool.min_nodes === undefined && pool.max_nodes === undefined
        ? '—' : (pool.min_nodes ?? '—') + ' ～ ' + (pool.max_nodes ?? '—'),
      pool.autoscaling === undefined ? '—' : pool.autoscaling ? translate('ui.enabled_8a4ef3e4') : translate('ui.closed_6744b4c6'),
    ],
  }
}

export default function NodePoolsPanel({ base, cluster, signal }: { base: string; signal: AbortSignal; cluster: ClusterAsset }) {
  return <ClusterSnapshotPanel base={base} signal={signal} cluster={cluster} label={translate('ui.node_pool')} unit={translate('ui.one')} read={readNodePools}>
    {(items) => <ConsoleTable columns={columns} rows={items.map(nodePoolRow)} />}
  </ClusterSnapshotPanel>
}
