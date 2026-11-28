import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function assetRenameFields(operation: OperationDetail): DetailField[] {
  const change = operation.database_rename_intent ?? operation.cache_rename_intent
  if (!change) return []
  return [
    [operation.cache_rename_intent ? translate('ui.cache_products') : translate('ui.database_products'), change.product],
    [translate('ui.original_name'), change.current_name || translate('ui.unnamed')],
    [translate('ui.expected_name'), change.name],
    [translate('ui.ownership_revision'), change.ownership_revision],
  ]
}
