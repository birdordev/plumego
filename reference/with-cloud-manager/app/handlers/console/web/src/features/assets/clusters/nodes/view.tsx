import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectURL } from '../../../session/project'
import type { Asset } from '../../types'
import type { ClusterAsset } from '../snapshot'

const NodesPanel = lazy(() => import('./NodesPanel'))

export type NodeCluster = ClusterAsset & Pick<Asset, 'ownership_revision'>

export function showNodes(cluster: NodeCluster, canExecute: boolean) {
  const base = projectURL()
  openDetail(translate('kubernetes.nodes.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.nodes.loading')}</p>}>
      <NodesPanel base={base} signal={signal} cluster={cluster} canExecute={canExecute} />
    </Suspense>
  ))
}
