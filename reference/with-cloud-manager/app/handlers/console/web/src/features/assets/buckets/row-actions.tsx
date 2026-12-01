import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { projectURL } from '../../session/project'
import type { ListAssetActions } from '../row-action'
import type { Asset } from '../types'

const BucketSettingPanel = lazy(() => import('./BucketSettingPanel'))

export const bucketActions: ListAssetActions = (asset, { canExecute }) =>
  asset.object_bucket && asset.inventory_state === 'observed'
    ? [{ label: translate('ui.view_version_control'), run: () => showSetting(asset, 'versioning', translate('ui.object_barrel_version_control'), canExecute) },
      { label: translate('ui.view_default_encryption'), run: () => showSetting(asset, 'encryption', translate('ui.default_encryption_for_object_drums'), canExecute) },
      { label: translate('ui.bucket_acl_view'), run: () => showSetting(asset, 'acl', translate('ui.bucket_acl_title'), false) }]
    : []

function showSetting(asset: Asset, setting: 'versioning' | 'encryption' | 'acl', title: string, canExecute: boolean) {
  const query = new URLSearchParams({ account: asset.account })
  const base = projectURL()
  const target = base + '/assets/object-buckets/' + encodeURIComponent(asset.id) + '/' + setting + '?' + query
  const mutation = canExecute && asset.ownership_revision > 0 && !asset.name.includes('.')
    ? { url: base + '/object-buckets/' + setting, account: asset.account, id: asset.id, revision: asset.ownership_revision }
    : undefined
  openDetail(title, (stamp, signal) => (
    <Suspense fallback={<p role="status">{translate('ui.bucket_setting_loading', title)}</p>}>
      <BucketSettingPanel target={target} name={asset.name} signal={signal} setting={setting} mutation={mutation} stamp={stamp} />
    </Suspense>
  ))
}
