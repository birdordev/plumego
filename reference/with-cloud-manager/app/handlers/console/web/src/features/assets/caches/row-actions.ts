import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showCacheBackupRequest } from './backup-request'
import { showCacheBackups } from './backups'
import { showCacheRename } from './rename'

const productsByProvider = new Map([
  ['tencent-cvm', 'tencent-redis'],
  ['alibaba-ecs', 'alibaba-tair'],
  ['huawei-ecs', 'huawei-dcs'],
])
const manualBackupProducts = new Set(['tencent-redis', 'huawei-dcs'])

export const cacheActions: ListAssetActions = (asset, { canExecute }) => {
  const cache = asset.cache_instance
  if (asset.inventory_state !== 'observed' || cache?.engine !== 'redis' ||
    productsByProvider.get(asset.provider) !== cache.product) return []
  const actions = [{ label: translate('ui.view_backup'), run: () => showCacheBackups(asset) }]
  if (canExecute && asset.ownership_revision > 0) {
    actions.push({ label: translate('ui.request_for_a_change_of_name'), run: () => showCacheRename(asset) })
    if (manualBackupProducts.has(cache.product)) {
      actions.push({ label: translate('ui.cache_backup_submit_title'), run: () => showCacheBackupRequest(asset) })
    }
  }
  return actions
}
