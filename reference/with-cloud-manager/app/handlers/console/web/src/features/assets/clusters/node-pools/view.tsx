import { translate } from '../../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'

const NodePoolsPanel = lazy(() => import('./NodePoolsPanel'))

export function showNodePools(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('ui.kubernetes_node_pool'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_node_pool')}</p>}>
      <NodePoolsPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
