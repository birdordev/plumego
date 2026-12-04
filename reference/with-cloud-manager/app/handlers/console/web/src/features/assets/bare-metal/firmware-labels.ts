import { translate } from '../../../shared/i18n/runtime'
import type { BareMetalHardware } from './hardware-schema'

export function bareMetalFirmwareText(firmware: BareMetalHardware['firmware']): string | undefined {
  if (!firmware) return

  const bmcVersions = firmware.bmc_firmware_versions?.join(', ')
  return [
    firmware.redfish_version && translate('ui.bare_metal_redfish_version', firmware.redfish_version),
    firmware.bios_version && translate('ui.bare_metal_bios_version', firmware.bios_version),
    bmcVersions && translate('ui.bare_metal_bmc_firmware_versions', bmcVersions),
  ].filter(Boolean).join(' · ')
}
