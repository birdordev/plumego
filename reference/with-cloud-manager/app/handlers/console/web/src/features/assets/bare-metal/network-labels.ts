import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import type { BareMetalHardware } from './hardware-schema'

export function bareMetalNetworkText(network: BareMetalHardware['network']): string | undefined {
  if (!network) return

  const speed = network.link_up_speed_mbps
  const activeSpeed = speed === undefined
    ? translate('ui.bare_metal_network_speed_unknown')
    : translate('ui.bare_metal_network_speed', formatNumber(BigInt(speed)))

  return [
    translate('ui.bare_metal_network_counts', formatNumber(network.interface_count), formatNumber(network.link_up)),
    network.link_down ? translate('ui.bare_metal_network_link_down', formatNumber(network.link_down)) : undefined,
    network.no_link ? translate('ui.bare_metal_network_no_link', formatNumber(network.no_link)) : undefined,
    network.disabled ? translate('ui.bare_metal_network_disabled', formatNumber(network.disabled)) : undefined,
    network.unknown ? translate('ui.bare_metal_network_unknown', formatNumber(network.unknown)) : undefined,
    network.link_up ? activeSpeed : undefined,
  ].filter(Boolean).join(' · ')
}
