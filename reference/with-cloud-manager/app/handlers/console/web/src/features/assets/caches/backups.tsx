import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const CacheBackupsPanel = lazy(() => import('./CacheBackupsPanel'))

export function showCacheBackups(asset: Asset) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region })
  const target = projectURL() + '/assets/caches/' + encodeURIComponent(asset.id) + '/backups?' + query
  openDetail(translate('ui.cache_backups'), (_, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.reading_backup_snapshots')}</p>}>
      <CacheBackupsPanel target={target} name={asset.name} signal={signal} />
    </Suspense>
  ))
}
