import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const ConfigurationPanel = lazy(() => import('./ConfigurationPanel'))

export function canViewLoadBalancerConfiguration(asset: Asset) {
  return asset.kind === 'load-balancer' && asset.load_balancer && asset.inventory_state === 'observed'
}

export function showLoadBalancerConfiguration(asset: Asset) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region })
  const target = projectURL() + '/assets/load-balancers/' + encodeURIComponent(asset.id) + '/configuration?' + query
  openDetail(translate('ui.load_balance_configuration'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.reading_last_complete_snapshot')}</p>}>
      <ConfigurationPanel target={target} asset={asset} signal={signal} />
    </Suspense>
  ))
}
