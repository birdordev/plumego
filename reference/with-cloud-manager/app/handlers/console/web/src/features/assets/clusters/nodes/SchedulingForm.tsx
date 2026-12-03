import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { OperationForm } from '../../../operations/forms/OperationForm'
import type { ClusterNode } from './schema'
import type { NodeCluster } from './view'

export function nodeSchedulingLabel(unschedulable: boolean) {
  return unschedulable ? translate('kubernetes.nodes.cordon') : translate('kubernetes.nodes.uncordon')
}

export function showNodeScheduling(base: string, cluster: NodeCluster, snapshot: string, node: ClusterNode) {
  const unschedulable = !node.unschedulable
  const label = nodeSchedulingLabel(unschedulable)
  const payload = () => ({
    account: cluster.account, region: cluster.region, asset_id: cluster.id, snapshot,
    uid: node.uid, name: node.name, unschedulable,
  })
  openDetail(label, (stamp) => <>
    <p>{node.name}<span className="minor">{node.uid}</span></p>
    <p className="hint">{translate('kubernetes.nodes.scheduling_hint')}</p>
    <OperationForm stamp={stamp} target={base + '/kubernetes-nodes/scheduling'} revision={cluster.ownership_revision}
      submitLabel={label} payload={payload} />
  </>)
}
