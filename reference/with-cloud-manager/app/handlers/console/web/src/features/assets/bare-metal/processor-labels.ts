import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import type { BareMetalProcessorFault, BareMetalProcessors } from './processor-schema'

const healthLabels = {
  warning: translate('ui.bare_metal_health_warning'),
  critical: translate('ui.bare_metal_health_critical'),
}

export function bareMetalProcessorText(processors?: BareMetalProcessors): string {
  if (!processors) return ''
  return [
    translate('ui.bare_metal_processor_coverage', formatNumber(processors.installed), formatNumber(processors.absent),
      formatNumber(processors.other), formatNumber(processors.unclassified)),
    translate('ui.bare_metal_processor_health_counts', formatNumber(processors.healthy), formatNumber(processors.warning),
      formatNumber(processors.critical), formatNumber(processors.unknown_health)),
  ].join(' · ')
}

export function bareMetalProcessorFaultText(fault: BareMetalProcessorFault): string {
  return translate('ui.bare_metal_processor_fault_socket', healthLabels[fault.health], fault.socket)
}
