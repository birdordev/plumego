import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { showBareMetalPXE } from './pxe'
import { showBareMetalPower } from './power'
import { showBareMetalReclaim } from './reclaim/view'

export const bareMetalActions: ListAssetActions = (asset, { canExecute }) => {
  if (asset.provider !== 'redfish' || asset.inventory_state !== 'observed' ||
    asset.ownership_revision <= 0) return []
  const reclaim = { label: translate('ui.recovery_and_attribution'), run: () => showBareMetalReclaim(asset) }
  if (!canExecute) return [reclaim]
  if (asset.status === 'off') return [
    reclaim,
    { label: translate('ui.requesting_to_turn_it_on'), run: () => showBareMetalPower(asset, 'power-on-bare-metal') },
    { label: translate('ui.configure_one_time_pxe'), run: () => showBareMetalPXE(asset, 'stage-bare-metal-pxe') },
    { label: translate('ui.cancel_one_time_pxe'), run: () => showBareMetalPXE(asset, 'cancel-bare-metal-pxe') },
  ]
  if (asset.status === 'on') return [reclaim, { label: translate('ui.request_for_graceful_shutdown'), run: () => showBareMetalPower(asset, 'shutdown-bare-metal') }]
  return [reclaim]
}
