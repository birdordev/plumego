import { formatDecimal, formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { bareMetalChassisText } from './chassis-labels'
import { bareMetalFirmwareText } from './firmware-labels'
import type { BareMetalHardware } from './hardware-schema'
import { bareMetalNetworkText } from './network-labels'
import { bareMetalStorageText } from './storage-labels'

const healthLabels = {
  ok: translate('ui.bare_metal_healthy'),
  warning: translate('ui.bare_metal_health_warning'),
  critical: translate('ui.bare_metal_health_critical'),
}

export function bareMetalHardwareText(details: BareMetalHardware | undefined): string {
  if (!details) return ''
  return [
    [details.manufacturer, details.model].filter(Boolean).join(' '),
    details.processor_count === undefined ? undefined : translate('ui.bare_metal_processor_count', formatNumber(details.processor_count)),
    details.core_count === undefined ? undefined : translate('ui.bare_metal_core_count', formatNumber(details.core_count)),
    details.logical_processor_count === undefined ? undefined : translate('ui.bare_metal_logical_processor_count', formatNumber(details.logical_processor_count)),
    details.memory_gib === undefined ? undefined : translate('ui.bare_metal_memory_gib', formatDecimal(details.memory_gib)),
    details.health === undefined ? undefined : healthLabels[details.health],
    bareMetalStorageText(details.storage),
    bareMetalNetworkText(details.network),
    bareMetalFirmwareText(details.firmware),
    bareMetalChassisText(details.chassis_health),
  ].filter(Boolean).join(' · ')
}

export function BareMetalHardwareSummary({ details }: { details: BareMetalHardware }) {
  const summary = bareMetalHardwareText(details)
  return summary ? <span className="minor">{summary}</span> : null
}
