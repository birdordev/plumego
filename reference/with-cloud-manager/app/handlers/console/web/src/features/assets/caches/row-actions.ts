import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showCacheBackupRequest } from './backup-request'
import { showCacheBackups } from './backups'
import { showCacheRename } from './rename'
import { showCacheRecoveryRequest, type CacheRecoveryFormOptions } from './recovery-request'

const productsByProvider = new Map([
  ['tencent-cvm', 'tencent-redis'],
  ['alibaba-ecs', 'alibaba-tair'],
  ['huawei-ecs', 'huawei-dcs'],
])

const recoveryPlacement = new Map<string, CacheRecoveryFormOptions>([
  ['tencent-redis', { securityGroupRequired: true }],
  ['alibaba-tair', { backupOperationSupported: true, note: translate('ui.cache_recovery_alibaba_hint') }],
  ['huawei-dcs', { destinationRequired: true, intro: translate('ui.cache_recovery_huawei_hint') }],
])

export const cacheActions: ListAssetActions = (asset, { canExecute }) => {
  const cache = asset.cache_instance
  if (asset.inventory_state !== 'observed' || cache?.engine !== 'redis' ||
    productsByProvider.get(asset.provider) !== cache.product) return []
  const editable = canExecute && asset.ownership_revision > 0
  const placement = editable ? recoveryPlacement.get(cache.product) : undefined
  const actions = [{ label: translate('ui.view_backup'), run: () => showCacheBackups(asset, placement) }]
  if (editable) {
    actions.push({ label: translate('ui.request_for_a_change_of_name'), run: () => showCacheRename(asset) })
    actions.push({ label: translate('ui.cache_backup_submit_title'), run: () => showCacheBackupRequest(asset) })
    if (placement) {
      actions.push({ label: translate('ui.cache_recovery_title'), run: () => showCacheRecoveryRequest(asset, placement) })
    }
  }
  return actions
}
