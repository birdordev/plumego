import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

export const maxVolumeResizeGiB = 32768

export function showVolumeResize(asset: Asset, current: number) {
  const target = projectURL() + '/volumes/resize'
  const capacity = z.string().regex(/^[0-9]+$/).transform(Number)
    .pipe(z.number().int().min(current + 1).max(maxVolumeResizeGiB))
  openDetail(translate('ui.i_m_applying_for_an_expansion_of_the_cloud'), (stamp) => <>
    <p>{translate('ui.asset_reference_with_revision', asset.account, asset.region, asset.id, asset.ownership_revision)}</p>
    <p>{translate('ui.volume_resize_approval_hint', formatNumber(current))}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_requests_for_extensions')}
      payload={(data) => {
        const result = capacity.safeParse(formText(data, 'target_gib'))
        if (!result.success) throw new Error(translate('ui.enter_a_whole_number_capacity_between_0_and_1_gib', current + 1, maxVolumeResizeGiB))
        return { account: asset.account, region: asset.region, asset_id: asset.id, current_gib: current, target_gib: result.data }
      }}>
      <label>{translate('ui.target_capacity_gib')}<input name="target_gib" type="number" min={current + 1} max={maxVolumeResizeGiB} step={1} required /></label>
      <p className="hint">{translate('ui.supports_exclusive_unattached_pay_as_you_go_data_disks_the_provid')}</p>
    </OperationForm>
  </>)
}
