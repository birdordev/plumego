import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const DatabaseRestoreWindowsPanel = lazy(() => import('./DatabaseRestoreWindowsPanel'))

export function showRestoreWindows(asset: Asset, canExecute: boolean) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region })
  const target = projectURL() + '/assets/databases/' + encodeURIComponent(asset.id) + '/restore-windows?' + query
  openDetail(translate('ui.database_recovery_time'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_recoverable_time')}</p>}>
      <DatabaseRestoreWindowsPanel target={target} asset={asset} canExecute={canExecute} signal={signal} />
    </Suspense>
  ))
}
