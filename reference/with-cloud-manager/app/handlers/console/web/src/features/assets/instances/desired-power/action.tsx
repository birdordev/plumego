import { lazy, Suspense } from 'react'
import { openDetail } from '../../../../shared/detail/store'
import { translate } from '../../../../shared/i18n/runtime'
import { projectPath } from '../../../session/project'
import { sessionSnapshot } from '../../../session/store'
import type { ListAssetActions } from '../../row-action'

const Panel = lazy(() => import('./DesiredPowerPanel'))
const Management = lazy(() => import('./PowerManagementPanel'))
const providers = new Set(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'])

export const desiredPowerActions: ListAssetActions = (asset, { canExecute }) => {
  const session = sessionSnapshot()
  if (!session || session.project.id !== asset.project || asset.ownership_source === 'pending' || !providers.has(asset.provider)) return []
  const admin = session.project.role === 'admin'
  const target = (endpoint: string) => {
    const query = new URLSearchParams({ account: asset.account, region: asset.region })
    return projectPath(session) + '/assets/instances/' + encodeURIComponent(asset.id) + '/' + endpoint + '?' + query
  }
  return [{ label: translate('ui.instance_desired_power'), run: () => {
    const correction = canExecute ? {
      target: projectPath(session) + '/instances/power-correction', account: asset.account, region: asset.region, asset_id: asset.id,
    } : undefined
    openDetail(translate('ui.instance_desired_power'), (stamp, signal) =>
      <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
        <Panel target={target('desired-power')} stamp={stamp} signal={signal} admin={admin} correction={correction} />
      </Suspense>)
  } }, { label: translate('ui.instance_power_management'), run: () => {
    openDetail(translate('ui.instance_power_management'), (stamp, signal) =>
      <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
        <Management target={target('power-management')}
          takeoverPath={projectPath(session) + '/assets/instance/' + encodeURIComponent(asset.id) + '/management/takeover?' + new URLSearchParams({ account: asset.account, region: asset.region })}
          stamp={stamp} signal={signal} role={session.project.role} />
      </Suspense>)
  } }]
}
