import { translate } from '../../../shared/i18n/runtime'
import type { AssetRowAction, ListAssetActions } from '../row-action'
import { canCreateSnapshot, canDeleteSnapshot, showSnapshotCreation, showSnapshotDeletion } from './actions'
import { showSnapshotRestore, showSnapshotRollback } from './recovery'

export const snapshotCreationActions: ListAssetActions = (asset, { canExecute }) => canExecute && canCreateSnapshot(asset)
  ? [{ label: translate('ui.create_snapshot'), run: () => showSnapshotCreation(asset) }]
  : []

export const snapshotActions: ListAssetActions = (asset, { canExecute }) => {
  if (!canExecute || !canDeleteSnapshot(asset)) return []
  const actions: AssetRowAction[] = []
  if (asset.snapshot?.class?.toLowerCase() !== 'archive') actions.push(
    { label: translate('ui.restore_to_new_disk'), run: () => showSnapshotRestore(asset) },
    { label: translate('ui.roll_back_to_the_clouds'), run: () => showSnapshotRollback(asset) },
  )
  actions.push({ label: translate('ui.request_for_deletion'), run: () => showSnapshotDeletion(asset) })
  return actions
}
