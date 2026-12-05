import { lazy, Suspense } from 'react'
import { openDetail } from '@/shared/detail/store'
import { translate } from '@/shared/i18n/runtime'
import { projectURL } from '@/features/session/project'
import type { ClusterAsset } from '../snapshot'

const NetworkPoliciesPanel = lazy(() => import('./NetworkPoliciesPanel'))

export function showNetworkPolicies(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.network_policies.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.network_policies.loading')}</p>}>
      <NetworkPoliciesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
