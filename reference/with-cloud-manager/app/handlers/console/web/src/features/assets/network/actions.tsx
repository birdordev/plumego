import { translate } from '@/shared/i18n/runtime'
import { openDetail } from '@/shared/detail/store'
import { OperationForm } from '@/features/operations/forms/OperationForm'
import { projectURL } from '@/features/session/project'
import type { Asset } from '../types'

export const networkDeletionLabels: Partial<Record<string, string>> = {
  network: translate('ui.request_to_delete_vpc'), subnet: translate('ui.request_to_delete_subnet'), 'security-group': translate('ui.request_to_delete_security_team'),
}

export function canDeleteNetwork(asset: Asset) {
  return Object.hasOwn(networkDeletionLabels, asset.kind) && hasCurrentNetworkOwnership(asset)
}

export function hasCurrentNetworkOwnership(asset: Asset) {
  return ['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'].includes(asset.provider) &&
    asset.inventory_state === 'observed' && asset.ownership_revision > 0
}

export function showNetworkDeletion(asset: Asset) {
  const title = networkDeletionLabels[asset.kind]
  if (!title) return
  const securityGroup = asset.kind === 'security-group'
  const target = projectURL() + '/network-operations/delete'
  openDetail(title, (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.name || asset.id} · {asset.id}</p>
    <p>{translate('ui.network_ownership_revision', asset.ownership_revision)}</p>
    <p className="hint">{translate('ui.deletion_is_permanent_associated_resources_block_deletion_indepen')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_deletion')}
      payload={(data) => ({ kind: asset.kind, account: asset.account, region: asset.region, asset_id: asset.id,
        confirm_rule_removal: securityGroup ? data.has('confirm_rule_removal') : undefined })}>
      {securityGroup ? <label><input type="checkbox" name="confirm_rule_removal" required />{translate('ui.confirm_that_all_rules_within_the_security_team_are_deleted_at_th')}</label> : null}
    </OperationForm>
  </>)
}

export function canRevokeRule(asset: Asset) {
  return asset.kind === 'security-group-rule' && asset.parent_id && asset.inventory_state === 'observed'
}

export function showSecurityRuleRevocation(asset: Asset) {
  const target = projectURL() + '/network-operations/revoke-rule'
  openDetail(translate('ui.request_to_revoke_the_security_unit_rules'), (stamp) => <>
    <p>{asset.name}</p><p>{asset.account} / {asset.region} · {asset.parent_id} · {asset.id}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_an_application_for_setting_aside')}
      payload={() => ({ account: asset.account, region: asset.region, parent_id: asset.parent_id, rule_id: asset.id })} />
  </>)
}
