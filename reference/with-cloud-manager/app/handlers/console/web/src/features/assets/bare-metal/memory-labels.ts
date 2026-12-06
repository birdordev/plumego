import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import type { BareMetalMemory, BareMetalMemoryFault } from './memory-schema'

const healthLabels = {
  warning: translate('ui.bare_metal_health_warning'),
  critical: translate('ui.bare_metal_health_critical'),
}

export function bareMetalMemoryText(memory?: BareMetalMemory): string {
  if (!memory) return ''
  return [
    translate('ui.bare_metal_memory_coverage', formatNumber(memory.slots), formatNumber(memory.installed),
      formatNumber(memory.absent), formatNumber(memory.unclassified)),
    translate('ui.bare_metal_memory_health_counts', formatNumber(memory.healthy), formatNumber(memory.warning),
      formatNumber(memory.critical), formatNumber(memory.unknown_health)),
    memory.installed_mib === undefined ? '' : translate('ui.bare_metal_memory_installed_mib', formatNumber(memory.installed_mib)),
  ].filter(Boolean).join(' · ')
}

export function bareMetalMemoryFaultText(fault: BareMetalMemoryFault): string {
  return translate('ui.bare_metal_memory_fault_location', healthLabels[fault.health], String(fault.socket),
    String(fault.controller), String(fault.channel), String(fault.slot))
}
