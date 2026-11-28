import { translate } from '../../../shared/i18n/runtime'
import type { AssetRowAction, ListAssetActions } from '../row-action'
import { showLoadBalancerRename } from './rename'
import { canViewLoadBalancerConfiguration, showLoadBalancerConfiguration } from './view'

export const loadBalancerActions: ListAssetActions = (asset, { canExecute }) => {
  if (!canViewLoadBalancerConfiguration(asset)) return []
  const actions: AssetRowAction[] = [{ label: translate('ui.view_configuration'), run: () => showLoadBalancerConfiguration(asset) }]
  if (canExecute && asset.ownership_revision > 0) actions.push({ label: translate('ui.request_for_a_change_of_name'), run: () => showLoadBalancerRename(asset) })
  return actions
}
