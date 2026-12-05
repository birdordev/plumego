import { OperationForm } from '@/features/operations/forms/OperationForm'
import { openDetail } from '@/shared/detail/store'
import { translate } from '@/shared/i18n/runtime'
import type { Workload } from './schema'
import type { WorkloadCluster } from './view'

export function showCronJobSuspension(base: string, cluster: WorkloadCluster, snapshot: string, item: Workload) {
  const suspended = !item.suspended
  const title = suspended ? translate('kubernetes.cronjobs.pause') : translate('kubernetes.cronjobs.resume')
  const payload = () => ({ account: cluster.account, region: cluster.region, asset_id: cluster.id, snapshot,
    uid: item.uid, namespace: item.namespace, name: item.name, suspended })
  openDetail(title, (stamp) => <>
    <p>{item.namespace} / {item.name}</p>
    <p className="hint">{suspended ? translate('kubernetes.cronjobs.pause_hint') : translate('kubernetes.cronjobs.resume_hint')}</p>
    <OperationForm stamp={stamp} target={base + '/kubernetes-cronjobs/suspension'} revision={cluster.ownership_revision}
      submitLabel={title} payload={payload} />
  </>)
}
