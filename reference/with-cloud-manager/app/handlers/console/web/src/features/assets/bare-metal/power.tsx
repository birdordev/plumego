import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

type Action = 'power-on-bare-metal' | 'shutdown-bare-metal'

export function showBareMetalPower(asset: Asset, action: Action) {
  const target = projectURL() + '/bare-metal/power'
  const label = action === 'power-on-bare-metal' ? translate('ui.turn_it_on') : translate('ui.an_elegant_shutdown')
  openDetail(translate('ui.application_for_nudity_metal') + label, (stamp) => <>
    <p>{asset.name} · {asset.account} / {asset.region} · {asset.id}</p>
    <p>{(translate('ui.ownership_revision') + ' ')}{asset.ownership_revision}{(' ' + translate('ui.account_power_access_and_independent_clearance_required'))}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submit') + label + translate('ui.applications')}
      payload={() => ({ account: asset.account, region: asset.region, asset_id: asset.id, action })} />
  </>)
}
