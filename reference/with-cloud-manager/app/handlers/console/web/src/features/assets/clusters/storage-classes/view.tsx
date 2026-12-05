import { lazy, Suspense } from 'react'
import { openDetail } from '@/shared/detail/store'
import { translate } from '@/shared/i18n/runtime'
import { projectURL } from '@/features/session/project'
import type { ClusterAsset } from '../snapshot'

const StorageClassesPanel = lazy(() => import('./StorageClassesPanel'))

export function showStorageClasses(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.storage_classes.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.storage_classes.loading')}</p>}>
      <StorageClassesPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
