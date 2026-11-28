import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

type Action = 'stage-bare-metal-pxe' | 'cancel-bare-metal-pxe'

export function showBareMetalPXE(asset: Asset, action: Action) {
  const target = projectURL() + '/bare-metal/pxe'
  const label = action === 'stage-bare-metal-pxe' ? translate('ui.configure_one_time_pxe') : translate('ui.cancel_one_time_pxe')
  openDetail(label, (stamp) => <>
    <p>{asset.name} · {asset.account} / {asset.region} · {asset.id}</p>
    <p>{(translate('ui.ownership_revision') + ' ')}{asset.ownership_revision}{(' ' + translate('ui.need_for_shutdown_and_independent_clearance_this_application_only'))}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_applications')}
      payload={() => ({ account: asset.account, region: asset.region, asset_id: asset.id, action })} />
  </>)
}
