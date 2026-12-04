import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const ClaimsPanel = lazy(() => import('./ClaimsPanel'))

export function showClaims(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.claims.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.claims.loading')}</p>}>
      <ClaimsPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
