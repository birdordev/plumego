import { useState } from 'react'
import { formatNumber } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import { z } from 'zod'
import { openDetail } from '../../../../shared/detail/store'
import { OperationForm } from '../../../operations/forms/OperationForm'
import type { Workload } from './schema'
import type { WorkloadCluster } from './view'

const replicaCount = z.number().int().min(0).max(100)
type Target = { base: string; cluster: WorkloadCluster; snapshot: string; item: Workload }

export function showWorkloadScale(base: string, cluster: WorkloadCluster, snapshot: string, item: Workload) {
  openDetail(translate('ui.adjust_working_load_copy'), (stamp) =>
    <ScaleForm base={base} cluster={cluster} snapshot={snapshot} item={item} stamp={stamp} />)
}

function ScaleForm({ base, cluster, snapshot, item, stamp }: Target & { stamp: number }) {
  const [replicas, setReplicas] = useState('')
  const showZero = replicas !== '' && Number(replicas) === 0
  const currentReplicas = item.desired === undefined ? translate('ui.unknown') : formatNumber(item.desired)
  return <>
    <p>{translate('ui.workload_replica_target', item.namespace, item.name, currentReplicas)}</p>
    <p className="hint">{translate('ui.once_submitted_independent_approval_is_required_and_the_actual_av')}</p>
    <OperationForm stamp={stamp} target={base + '/kubernetes-workloads/scale'} revision={cluster.ownership_revision}
      submitLabel={translate('ui.submission_of_a_copy_adjustment_request')} payload={(data) => {
        const value = data.get('replicas')
        const desired = replicaCount.safeParse(typeof value === 'string' && value.trim() !== '' ? Number(value) : undefined)
        if (!desired.success || desired.data === item.desired) throw new Error(translate('kubernetes.scale.invalid_replicas'))
        return { account: cluster.account, region: cluster.region, asset_id: cluster.id, snapshot,
          uid: item.uid, namespace: item.namespace, kind: item.kind, name: item.name, replicas: desired.data }
      }}>
      <label>{translate('ui.number_of_copies_of_target')}<input name="replicas" type="number" min={0} max={100} step={1}
        value={replicas} onChange={(event) => setReplicas(event.target.value)} aria-describedby={showZero ? 'workload-scale-zero-hint' : undefined} required /></label>
      {showZero && <p id="workload-scale-zero-hint" className="hint">{translate('kubernetes.scale.zero_hint')}</p>}
    </OperationForm>
  </>
}
