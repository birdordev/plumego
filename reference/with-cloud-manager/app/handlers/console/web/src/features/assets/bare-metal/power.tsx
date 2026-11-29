import { translate } from '../../../shared/i18n/runtime'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

type Action = 'power-on-bare-metal' | 'shutdown-bare-metal'

export function showBareMetalPower(asset: Asset, action: Action) {
  const target = projectURL() + '/bare-metal/power'
  const powerOn = action === 'power-on-bare-metal'
  const title = powerOn ? translate('ui.bare_metal_power_on_request') : translate('ui.bare_metal_shutdown_request')
  const submitLabel = powerOn ? translate('ui.bare_metal_submit_power_on') : translate('ui.bare_metal_submit_shutdown')
  openDetail(title, (stamp) => <>
    <p>{asset.name} · {asset.account} / {asset.region} · {asset.id}</p>
    <p>{translate('ui.bare_metal_power_approval_hint', asset.ownership_revision)}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={submitLabel}
      payload={() => ({ account: asset.account, region: asset.region, asset_id: asset.id, action })} />
  </>)
}
