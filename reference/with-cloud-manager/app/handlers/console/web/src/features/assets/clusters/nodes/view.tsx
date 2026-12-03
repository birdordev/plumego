import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const NodesPanel = lazy(() => import('./NodesPanel'))

export function showNodes(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.nodes.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.nodes.loading')}</p>}>
      <NodesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
