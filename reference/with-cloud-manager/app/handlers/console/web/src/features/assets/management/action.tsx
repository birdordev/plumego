import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { projectPath } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import type { ListAssetActions } from '../row-action'

const Panel = lazy(() => import('./ManagementPanel'))
const labels = new Map([
  ['volume', {
    title: translate('ui.volume_management'), help: translate('ui.volume_management_help'),
    save: translate('ui.volume_management_save'), invalid: translate('ui.volume_management_invalid'),
  }],
  ['network', {
    title: translate('ui.network_management'), help: translate('ui.network_management_help'),
    save: translate('ui.network_management_save'), invalid: translate('ui.network_management_invalid'),
  }],
  ['service', {
    title: translate('ui.service_management'), help: translate('ui.service_management_help'),
    save: translate('ui.service_management_save'), invalid: translate('ui.service_management_invalid'),
  }],
  ['artifact', {
    title: translate('ui.recovery_asset_management'), help: translate('ui.recovery_asset_management_help'),
    save: translate('ui.recovery_asset_management_save'), invalid: translate('ui.recovery_asset_management_invalid'),
  }],
])

export const assetManagementActions: ListAssetActions = (asset) => {
  const copy = labels.get(asset.management_class ?? '')
  if (!copy) return []
  const session = sessionSnapshot()
  if (!session || session.project.id !== asset.project || asset.ownership_source === 'pending' || asset.inventory_state !== 'observed') return []
  return [{ label: copy.title, run: () => {
    const query = new URLSearchParams({ account: asset.account, region: asset.region })
    const target = projectPath(session) + '/assets/' + encodeURIComponent(asset.kind) + '/' + encodeURIComponent(asset.id) + '/management?' + query
    openDetail(copy.title, (stamp, signal) =>
      <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
        <Panel {...copy} target={target} stamp={stamp} signal={signal} admin={session.project.role === 'admin'} />
      </Suspense>)
  } }]
}
