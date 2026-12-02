import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showBackups } from './backups'
import { showDatabaseBackupRequest } from './backup-request'
import { showDatabaseRename } from './rename'
import { showRestoreWindows } from './restore-windows'

const productsByProvider = new Map<string, readonly string[]>([
  ['tencent-cvm', ['tencent-cdb', 'tencent-postgresql', 'tencent-sqlserver']],
  ['alibaba-ecs', ['alibaba-rds']],
  ['huawei-ecs', ['huawei-rds']],
])

const restoreEngines = new Map<string, readonly string[]>([
  ['tencent-cdb', ['mysql']],
  ['tencent-postgresql', ['postgresql']],
  ['tencent-sqlserver', ['sqlserver']],
  ['alibaba-rds', ['mysql', 'postgresql', 'mariadb']],
  ['huawei-rds', ['mysql', 'postgresql', 'sqlserver']],
])

const manualBackupEngines = new Map<string, readonly string[]>([
  ['tencent-cdb', ['mysql']],
  ['tencent-postgresql', ['postgresql']],
  ['tencent-sqlserver', ['sqlserver']],
  ['alibaba-rds', ['mysql', 'postgresql', 'sqlserver', 'mariadb']],
  ['huawei-rds', ['mysql', 'postgresql', 'sqlserver']],
])

export const databaseActions: ListAssetActions = (asset, { canExecute }) => {
  const database = asset.database_instance
  if (asset.inventory_state !== 'observed' || !database || !productsByProvider.get(asset.provider)?.includes(database.product)) return []
  const actions = [{ label: translate('ui.view_backup'), run: () => showBackups(asset, canExecute) }]
  if (restoreEngines.get(database.product)?.includes(database.engine)) {
    actions.push({ label: translate('ui.view_recoverable_time'), run: () => showRestoreWindows(asset, canExecute) })
  }
  if (canExecute && asset.ownership_revision > 0) {
    actions.push({ label: translate('ui.request_for_a_change_of_name'), run: () => showDatabaseRename(asset) })
    if (manualBackupEngines.get(database.product)?.includes(database.engine)) {
      actions.push({ label: translate('ui.database_manual_backup'), run: () => showDatabaseBackupRequest(asset) })
    }
  }
  return actions
}
