import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const IngressesPanel = lazy(() => import('./IngressesPanel'))

export function showIngresses(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.ingresses.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.ingresses.loading')}</p>}>
      <IngressesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
