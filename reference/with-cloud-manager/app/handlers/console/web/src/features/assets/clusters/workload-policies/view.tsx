import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const WorkloadPoliciesPanel = lazy(() => import('./WorkloadPoliciesPanel'))

export function showWorkloadPolicies(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.workload_policies.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.workload_policies.loading')}</p>}>
      <WorkloadPoliciesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
