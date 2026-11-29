import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import { z } from 'zod'
import { openDetail } from '../../../../shared/detail/store'
import { OperationForm } from '../../../operations/forms/OperationForm'
import type { Workload } from './schema'
import type { WorkloadCluster } from './view'

const replicaCount = z.number().int().min(1).max(100)
type Target = { base: string; cluster: WorkloadCluster; snapshot: string; item: Workload }

export function showWorkloadScale(base: string, cluster: WorkloadCluster, snapshot: string, item: Workload) {
  openDetail(translate('ui.adjust_working_load_copy'), (stamp) =>
    <ScaleForm base={base} cluster={cluster} snapshot={snapshot} item={item} stamp={stamp} />)
}

function ScaleForm({ base, cluster, snapshot, item, stamp }: Target & { stamp: number }) {
  const currentReplicas = item.desired === undefined ? translate('ui.unknown') : formatNumber(item.desired)
  return <>
    <p>{translate('ui.workload_replica_target', item.namespace, item.name, currentReplicas)}</p>
    <p className="hint">{translate('ui.once_submitted_independent_approval_is_required_and_the_actual_av')}</p>
    <OperationForm stamp={stamp} target={base + '/kubernetes-workloads/scale'} revision={cluster.ownership_revision}
      submitLabel={translate('ui.submission_of_a_copy_adjustment_request')} payload={(data) => {
        const desired = replicaCount.safeParse(Number(data.get('replicas')))
        if (!desired.success || desired.data === item.desired) throw new Error(translate('ui.enter_an_integer_with_a_range_of_1_to_100_different_from_the_curr'))
        return { account: cluster.account, region: cluster.region, asset_id: cluster.id, snapshot,
          uid: item.uid, namespace: item.namespace, kind: item.kind, name: item.name, replicas: desired.data }
      }}>
      <label>{translate('ui.number_of_copies_of_target')}<input name="replicas" type="number" min={1} max={100} step={1} required /></label>
    </OperationForm>
  </>
}
