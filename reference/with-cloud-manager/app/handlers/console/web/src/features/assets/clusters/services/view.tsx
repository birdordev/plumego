import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const ServicesPanel = lazy(() => import('./ServicesPanel'))

export function showServices(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.services.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.services.loading')}</p>}>
      <ServicesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
