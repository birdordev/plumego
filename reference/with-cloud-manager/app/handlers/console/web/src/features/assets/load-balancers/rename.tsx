import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const namePattern = '[A-Za-z][A-Za-z0-9_\\-]{1,59}'

export function showLoadBalancerRename(asset: Asset, component: { id: string; name?: string } | null = null, isGroup = false) {
  const label = component ? (isGroup ? translate('ui.backend_group') : translate('ui.listener')) : translate('ui.load_balance')
  const currentName = (component || asset).name || ''
  const suffix = component ? (isGroup ? 'rename-target-group' : 'rename-listener') : 'rename'
  const target = projectURL() + '/load-balancers/' + suffix
  const title = !component ? translate('ui.load_balancer_rename_request')
    : isGroup ? translate('ui.load_balancer_backend_group_rename_request') : translate('ui.load_balancer_listener_rename_request')
  openDetail(title, (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.asset_name_approval_hint', currentName || translate('ui.unnamed'))}</p>
    {component ? <p>{translate('ui.load_balancer_component_reference', label, component.id)}</p> : null}
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_a_change_of_name')}
      payload={(data) => {
        const name = formText(data, 'name')
        if (name === currentName) throw new Error(translate('ui.please_fill_in_a_new_name_that_differs_from_the_current_name'))
        return { account: asset.account, region: asset.region, asset_id: asset.id,
          ...(component && { [isGroup ? 'target_group_id' : 'listener_id']: component.id }), current_name: currentName, name }
      }}>
      <label>{translate('ui.new_name')}<input name="name" required maxLength={60} pattern={namePattern} /></label>
    </OperationForm>
  </>)
}
