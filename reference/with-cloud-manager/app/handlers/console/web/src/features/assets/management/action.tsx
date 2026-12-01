import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { projectPath } from '../../session/project'
import { sessionSnapshot } from '../../session/store'
import type { ListAssetActions } from '../row-action'

const Panel = lazy(() => import('./ManagementPanel'))
const providers = new Set(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'])
const networkKinds = new Set(['network', 'subnet', 'security-group', 'elastic-ip', 'load-balancer', 'dns-zone'])

const volume = {
  title: translate('ui.volume_management'), help: translate('ui.volume_management_help'),
  save: translate('ui.volume_management_save'), invalid: translate('ui.volume_management_invalid'),
}
const network = {
  title: translate('ui.network_management'), help: translate('ui.network_management_help'),
  save: translate('ui.network_management_save'), invalid: translate('ui.network_management_invalid'),
}

export const assetManagementActions: ListAssetActions = (asset) => {
  const isVolume = asset.kind === 'volume'
  if ((!isVolume && !networkKinds.has(asset.kind)) || !providers.has(asset.provider)) return []
  const session = sessionSnapshot()
  if (!session || session.project.id !== asset.project || asset.ownership_source === 'pending' || asset.inventory_state !== 'observed') return []
  const copy = isVolume ? volume : network
  return [{ label: copy.title, run: () => {
    const query = new URLSearchParams({ account: asset.account, region: asset.region })
    const resource = isVolume ? 'volumes' : 'network-resources/' + asset.kind
    const target = projectPath(session) + '/assets/' + resource + '/' + encodeURIComponent(asset.id) + '/management?' + query
    openDetail(copy.title, (stamp, signal) =>
      <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
        <Panel {...copy} target={target} stamp={stamp} signal={signal} admin={session.project.role === 'admin'} />
      </Suspense>)
  } }]
}
