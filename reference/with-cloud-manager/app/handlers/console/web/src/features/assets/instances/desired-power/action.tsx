import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectPath } from '../../../session/project'
import { sessionSnapshot } from '../../../session/store'
import type { ListAssetActions } from '../../row-action'

const Panel = lazy(() => import('./DesiredPowerPanel'))
const providers = new Set(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'])

export const desiredPowerActions: ListAssetActions = (asset, { canExecute }) => {
  const session = sessionSnapshot()
  if (!session || session.project.id !== asset.project || asset.ownership_source === 'pending' || !providers.has(asset.provider)) return []
  return [{ label: translate('ui.instance_desired_power'), run: () => {
    const query = new URLSearchParams({ account: asset.account, region: asset.region })
    const base = projectPath(session)
    const target = base + '/assets/instances/' + encodeURIComponent(asset.id) + '/desired-power?' + query
    const correction = canExecute ? {
      target: base + '/instances/power-correction', account: asset.account, region: asset.region, asset_id: asset.id,
    } : undefined
    openDetail(translate('ui.instance_desired_power'), (stamp, signal) =>
      <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
        <Panel target={target} stamp={stamp} signal={signal} admin={session.project.role === 'admin'} correction={correction} />
      </Suspense>)
  } }]
}
