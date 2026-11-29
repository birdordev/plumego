import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'
import type { BackendMember } from './schema'

export function showLoadBalancerBackendWeight(asset: Asset, member: BackendMember) {
  const target = projectURL() + '/load-balancers/backend-weight'
  const currentWeight = member.weight === undefined ? translate('ui.unknown') : formatNumber(member.weight)
  openDetail(translate('ui.request_to_modify_backend_weights'), (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.load_balancer_backend_weight_reference', member.group_id, member.key, member.port, currentWeight)}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.right_of_submission_to_reiterate_request')}
      payload={(data) => {
        const weight = Number(data.get('weight'))
        if (weight === member.weight) throw new Error(translate('ui.please_fill_in_a_new_weight_different_from_the_current_weight'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, target_group_id: member.group_id,
          member_key: member.key, current_weight: member.weight, weight }
      }}>
      <label>{translate('ui.new_weight')}<input name="weight" type="number" min={0} max={100} step={1} defaultValue={member.weight} required /></label>
    </OperationForm>
  </>)
}

export function showLoadBalancerBackendDetach(asset: Asset, member: BackendMember) {
  const target = projectURL() + '/load-balancers/detach-backend'
  openDetail(translate('ui.request_to_untie_backend_members'), (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.load_balancer_backend_reference', member.group_id, member.key, member.port)}</p>
    <p>{translate('ui.confirm_that_existing_connections_have_been_drained_as_required_b')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_an_application_for_release')}
      payload={(data) => ({ account: asset.account, region: asset.region, asset_id: asset.id, target_group_id: member.group_id,
        member_key: member.key, confirm_detach: data.has('confirm_detach') })}>
      <label><input type="checkbox" name="confirm_detach" required />{translate('ui.confirm_the_release_of_the_member')}</label>
    </OperationForm>
  </>)
}
