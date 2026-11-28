import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { canReleaseElasticIP, canUnbindElasticIP, showElasticIPRelease } from './actions'
import { showElasticIPBinding } from './binding'

export const elasticIPActions: ListAssetActions = (asset, { canExecute }) => {
  if (!canExecute) return []
  if (canReleaseElasticIP(asset)) return [
    { label: translate('ui.application_for_binding'), run: () => showElasticIPBinding(asset, true) },
    { label: translate('ui.request_for_release'), run: () => showElasticIPRelease(asset) },
  ]
  return canUnbindElasticIP(asset) ? [{ label: translate('ui.request_to_untie'), run: () => showElasticIPBinding(asset, false) }] : []
}
