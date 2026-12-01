import { createElement, lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { projectPath } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import type { Asset } from '../types'
import type { ListAssetActions } from '../row-action'
import { showVolumeCreation, supportsVolumeCreation } from './create'
import { maxVolumeResizeGiB, showVolumeResize } from './resize'
import { showVolumeRelease } from './release'

function hasObservedDisk(asset: Asset) {
  return asset.inventory_state === 'observed' && asset.ownership_revision > 0 && asset.volume?.size_gib !== undefined
}

const detachedStates = new Map([['tencent-cvm', 'UNATTACHED'], ['alibaba-ecs', 'Available'], ['huawei-ecs', 'available']])
const ManagementPanel = lazy(() => import('./VolumeManagementPanel'))

export const volumeManagementActions: ListAssetActions = (asset) => {
  const session = sessionSnapshot()
  if (!session || session.project.id !== asset.project || asset.ownership_source === 'pending' ||
      asset.inventory_state !== 'observed' || !detachedStates.has(asset.provider)) return []
  return [{ label: translate('ui.volume_management'), run: () => {
    const query = new URLSearchParams({ account: asset.account, region: asset.region })
    const target = projectPath(session) + '/assets/volumes/' + encodeURIComponent(asset.id) + '/management?' + query
    openDetail(translate('ui.volume_management'), (stamp, signal) =>
      createElement(Suspense, { fallback: createElement('p', { role: 'status' }, translate('ui.loading_page')) },
        createElement(ManagementPanel, { target, stamp, signal, admin: session.project.role === 'admin' })))
  } }]
}

function isPublicDataDisk(asset: Asset) {
  return detachedStates.has(asset.provider) &&
    (asset.provider === 'huawei-ecs' ? asset.volume?.bootable === false : asset.volume?.usage === 'data')
}

export const volumeResizeActions: ListAssetActions = (asset, { canExecute }) => {
  const current = asset.volume?.size_gib
  return canExecute && hasObservedDisk(asset) && isPublicDataDisk(asset) &&
    current !== undefined && current < maxVolumeResizeGiB && detachedStates.get(asset.provider) === asset.status
    ? [{ label: translate('ui.application_for_extension'), run: () => showVolumeResize(asset, current) }] : []
}

export const volumeReleaseActions: ListAssetActions = (asset, { canExecute }) =>
  canExecute && hasObservedDisk(asset) && isPublicDataDisk(asset)
    ? [{ label: translate('ui.release_preview'), run: () => showVolumeRelease(asset) }] : []

export const volumeCreationActions: ListAssetActions = (zone, { canExecute }) =>
  canExecute && supportsVolumeCreation(zone) ? [{ label: translate('ui.application_for_cloud_disk'), run: () => showVolumeCreation(zone) }] : []
