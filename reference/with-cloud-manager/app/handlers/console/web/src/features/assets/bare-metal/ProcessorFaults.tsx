import { translate } from '@/shared/i18n/runtime'
import { bareMetalProcessorFaultText } from './processor-labels'
import type { BareMetalProcessorFault } from './processor-schema'

export function ProcessorFaults({ faults }: { faults?: BareMetalProcessorFault[] }) {
  if (!faults?.length) return null
  return <details className="minor">
    <summary>{translate('ui.bare_metal_processor_fault_sockets')}</summary>
    <ul>{faults.map((fault) => <li key={fault.socket}>{bareMetalProcessorFaultText(fault)}</li>)}</ul>
  </details>
}
