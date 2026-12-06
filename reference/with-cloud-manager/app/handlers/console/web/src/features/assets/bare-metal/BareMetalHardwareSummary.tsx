import { formatDecimal, formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import { bareMetalChassisText } from './chassis-labels'
import { bareMetalFirmwareText } from './firmware-labels'
import type { BareMetalHardware } from './hardware-schema'
import { bareMetalMemoryFaultText, bareMetalMemoryText } from './memory-labels'
import { bareMetalNetworkText } from './network-labels'
import { bareMetalProcessorFaultText, bareMetalProcessorText } from './processor-labels'
import { ProcessorFaults } from './ProcessorFaults'
import { bareMetalStorageText } from './storage-labels'

const healthLabels = {
  ok: translate('ui.bare_metal_healthy'),
  warning: translate('ui.bare_metal_health_warning'),
  critical: translate('ui.bare_metal_health_critical'),
}

export function bareMetalHardwareText(details: BareMetalHardware | undefined, includeFaultLocations = false): string {
  if (!details) return ''
  return [
    [details.manufacturer, details.model].filter(Boolean).join(' '),
    details.processor_count === undefined ? undefined : translate('ui.bare_metal_processor_count', formatNumber(details.processor_count)),
    details.core_count === undefined ? undefined : translate('ui.bare_metal_core_count', formatNumber(details.core_count)),
    details.logical_processor_count === undefined ? undefined : translate('ui.bare_metal_logical_processor_count', formatNumber(details.logical_processor_count)),
    details.memory_gib === undefined ? undefined : translate('ui.bare_metal_memory_gib', formatDecimal(details.memory_gib)),
    bareMetalProcessorText(details.processors),
    includeFaultLocations ? details.processors?.fault_sockets?.map(bareMetalProcessorFaultText).join(' · ') : undefined,
    bareMetalMemoryText(details.memory),
    includeFaultLocations ? details.memory?.fault_locations?.map(bareMetalMemoryFaultText).join(' · ') : undefined,
    details.health === undefined ? undefined : healthLabels[details.health],
    bareMetalStorageText(details.storage),
    bareMetalNetworkText(details.network),
    bareMetalFirmwareText(details.firmware),
    bareMetalChassisText(details.chassis_health),
  ].filter(Boolean).join(' · ')
}

export function BareMetalHardwareSummary({ details }: { details: BareMetalHardware }) {
  const summary = bareMetalHardwareText(details)
  const faults = details.memory?.fault_locations
  return <>
    {summary && <span className="minor">{summary}</span>}
    <ProcessorFaults faults={details.processors?.fault_sockets} />
    {!!faults?.length && <details className="minor">
      <summary>{translate('ui.bare_metal_memory_fault_locations')}</summary>
      <ul>{faults.map((fault) => <li key={`${fault.socket}/${fault.controller}/${fault.channel}/${fault.slot}`}>{bareMetalMemoryFaultText(fault)}</li>)}</ul>
    </details>}
  </>
}
