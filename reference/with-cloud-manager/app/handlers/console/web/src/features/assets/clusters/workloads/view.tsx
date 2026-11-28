import { translate } from '../../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { projectURL } from '../../../session/project'
import type { ClusterAsset } from '../snapshot'
import type { Asset } from '../../types'

const WorkloadsPanel = lazy(() => import('./WorkloadsPanel'))

export type WorkloadCluster = ClusterAsset & Pick<Asset, 'ownership_revision'>

export function showWorkloads(cluster: WorkloadCluster, canExecute: boolean) {
  const base = projectURL()
  openDetail(translate('ui.kubernetes_job_load'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_task_load')}</p>}>
      <WorkloadsPanel base={base} signal={signal} cluster={cluster} canExecute={canExecute} />
    </Suspense>
  ))
}
