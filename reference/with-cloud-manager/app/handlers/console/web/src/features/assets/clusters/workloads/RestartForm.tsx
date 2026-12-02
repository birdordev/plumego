import { translate } from '../../../../shared/i18n/runtime'
import { formatNumber } from '../../../../shared/display/number'
import { openDetail } from '../../../../shared/detail/store'
import { OperationForm } from '../../../operations/forms/OperationForm'
import type { Workload } from './schema'
import type { WorkloadCluster } from './view'

export function showWorkloadRestart(base: string, cluster: WorkloadCluster, snapshot: string, item: Workload) {
  if (item.desired === undefined) return
  const replicas = formatNumber(item.desired)
  const payload = () => ({ account: cluster.account, region: cluster.region, asset_id: cluster.id, snapshot,
    uid: item.uid, namespace: item.namespace, kind: item.kind, name: item.name })
  openDetail(translate('kubernetes.restart.title'), (stamp) => <>
    <p>{translate('ui.workload_replica_target', item.namespace, item.name, replicas)}</p>
    <p className="hint">{translate('kubernetes.restart.hint')}</p>
    <OperationForm stamp={stamp} target={base + '/kubernetes-workloads/restart'} revision={cluster.ownership_revision}
      submitLabel={translate('kubernetes.restart.submit')} payload={payload} />
  </>)
}
