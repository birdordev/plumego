import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const NamespacePoliciesPanel = lazy(() => import('./NamespacePoliciesPanel'))

export function showNamespacePolicies(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.namespace_policies.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.namespace_policies.loading')}</p>}>
      <NamespacePoliciesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
