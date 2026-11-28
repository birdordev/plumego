import { translate } from '../../../../shared/i18n/runtime'
import { DetailForm } from '../../../../shared/detail/DetailForm'
import { formText } from '../../../../shared/detail/form-values'
import type { Project } from '../../../session/store'
import type { Asset } from '../../types'
import { transferReclaimedAsset } from './api'
import type { Reclaim, TransferredOwnership } from './schema'

type Props = {
  project: string; asset: Asset; reclaim: Reclaim; destinations: Project[]; stamp: number
  onSaved: (value: TransferredOwnership) => void
}

export function ReclaimTransferForm({ project, asset, reclaim, destinations, stamp, onSaved }: Props) {
  if (!destinations.length) return <p>{translate('ui.there_are_no_other_projects_that_can_be_managed_by_the_current_id')}</p>
  async function submit(data: FormData) {
    const target = formText(data, 'project')
    if (!destinations.some((destination) => destination.id === target)) throw new Error(translate('ui.please_select_a_valid_target_item'))
    return transferReclaimedAsset(project, asset, reclaim, target)
  }

  return <DetailForm stamp={stamp} submitLabel={translate('ui.confirm_transfer_attribution')} onSubmit={submit} onSaved={onSaved}>
    <p>{translate('ui.the_transfer_will_consume_this_clearance_certificate')}</p>
    <label>{translate('ui.target_items')}<select name="project" required defaultValue="">
      <option value="">{translate('ui.please_choose')}</option>
      {destinations.map((destination) => <option key={destination.id} value={destination.id}>{destination.id}</option>)}
    </select></label>
  </DetailForm>
}
