import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import type { BareMetalHardware } from './hardware-schema'

export function bareMetalStorageText(storage: BareMetalHardware['storage']): string | undefined {
  if (!storage) return

  const unknown = storage.drive_count - storage.healthy_drives - storage.warning_drives - storage.critical_drives
  return [
    translate('ui.bare_metal_storage_counts', formatNumber(storage.subsystem_count), formatNumber(storage.drive_count)),
    storage.raw_capacity_bytes === undefined ? translate('ui.bare_metal_storage_capacity_unknown')
      : translate('ui.bare_metal_storage_capacity_bytes', formatNumber(BigInt(storage.raw_capacity_bytes))),
    storage.warning_drives ? translate('ui.bare_metal_storage_warning_drives', formatNumber(storage.warning_drives)) : undefined,
    storage.critical_drives ? translate('ui.bare_metal_storage_critical_drives', formatNumber(storage.critical_drives)) : undefined,
    unknown > 0 ? translate('ui.bare_metal_storage_unknown_health', formatNumber(unknown)) : undefined,
  ].filter(Boolean).join(' · ')
}
