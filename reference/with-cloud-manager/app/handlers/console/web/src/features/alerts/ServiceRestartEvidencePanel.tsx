import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { DetailFields } from '@/shared/components/DetailFields'
import { timestamp } from '@/shared/display/time'
import { translate } from '@/shared/i18n/runtime'
import type { ServiceRestartEvidence } from './schema'

export function ServiceRestartEvidencePanel({ evidence }: { evidence: ServiceRestartEvidence }) {
  return <section>
    <h4>{translate('host_threshold.restart_trigger_evidence')}</h4>
    <DetailFields fields={[
      [translate('host_threshold.restart_window_start'), timestamp(evidence.window_start)],
      [translate('host_threshold.restart_window_end'), timestamp(evidence.window_end)],
      [translate('host_threshold.restart_increase_value'), evidence.threshold],
    ]} />
    <ConsoleTable columns={[
      translate('host_threshold.restart_service'),
      translate('host_threshold.restart_start_count'),
      translate('host_threshold.restart_end_count'),
      translate('host_threshold.restart_delta'),
    ]} rows={evidence.services.map((service) => ({
      key: service.name,
      cells: [<bdi>{service.name}</bdi>, service.start_count, service.end_count, service.end_count - service.start_count],
    }))} />
  </section>
}
