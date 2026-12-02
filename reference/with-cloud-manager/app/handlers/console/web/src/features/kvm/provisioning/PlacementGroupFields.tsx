import { translate } from '../../../shared/i18n/runtime'
import { placementPolicyLabels } from '../labels'
import { siteIDPattern } from '../schema'

export function PlacementGroupFields() {
  return <>
    <label>{translate('ui.kvm_placement_group')}<input name="group_id" maxLength={64} pattern={siteIDPattern} /></label>
    <label>{translate('ui.kvm_placement_group_policy')}<select name="group_policy">
      <option value="">{translate('ui.kvm_placement_no_group')}</option>
      {Object.entries(placementPolicyLabels).map(([policy, label]) => <option key={policy} value={policy}>{label}</option>)}
    </select></label>
  </>
}
