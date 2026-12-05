import { translate } from '@/shared/i18n/runtime'
import type { AssetRowAction, ListAssetActions } from '../row-action'
import { canDeleteNetwork, canRevokeRule, hasCurrentNetworkOwnership, networkDeletionLabels, showNetworkDeletion, showSecurityRuleRevocation } from './actions'
import { showSecurityRuleCreation } from './rule-creation'

export const networkActions: ListAssetActions = (asset, { canExecute }) => {
  if (!canExecute) return []
  const actions: AssetRowAction[] = []
  if (asset.kind === 'security-group' && hasCurrentNetworkOwnership(asset)) {
    actions.push({ label: translate('ui.request_security_rule_creation'), run: () => showSecurityRuleCreation(asset) })
  }
  const label = canDeleteNetwork(asset) && networkDeletionLabels[asset.kind]
  if (label) actions.push({ label, run: () => showNetworkDeletion(asset) })
  if (canRevokeRule(asset)) actions.push({ label: translate('ui.application_for_withdrawal'), run: () => showSecurityRuleRevocation(asset) })
  return actions
}
