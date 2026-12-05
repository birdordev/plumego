import { lazy, Suspense } from 'react'
import { openDetail } from '@/shared/detail/store'
import { translate } from '@/shared/i18n/runtime'
import { projectURL } from '@/features/session/project'
import type { ClusterAsset } from '../snapshot'

const VolumeSnapshotsPanel = lazy(() => import('./VolumeSnapshotsPanel'))

export function showVolumeSnapshots(cluster: ClusterAsset) {
  const base = projectURL()
  openDetail(translate('kubernetes.volume_snapshots.title'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('kubernetes.volume_snapshots.loading')}</p>}>
      <VolumeSnapshotsPanel base={base} signal={signal} cluster={cluster} />
    </Suspense>
  ))
}
