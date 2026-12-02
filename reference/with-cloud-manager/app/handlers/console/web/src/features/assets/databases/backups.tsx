import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const DatabaseBackupsPanel = lazy(() => import('./DatabaseBackupsPanel'))

export function showBackups(asset: Asset, canExecute: boolean) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region })
  const target = projectURL() + '/assets/databases/' + encodeURIComponent(asset.id) + '/backups?' + query
  openDetail(translate('ui.database_backup'), (_stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.loading_backup')}</p>}>
      <DatabaseBackupsPanel target={target} asset={asset} canExecute={canExecute} signal={signal} />
    </Suspense>
  ))
}
