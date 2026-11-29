import { formatSeconds } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { DetailFields } from '../../../shared/components/DetailFields'
import { openDetail } from '../../../shared/detail/store'
import { formatDecimal, formatPrecisePercent } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import type { IdleInstance } from './schema'

export function formatNetwork(rate: number | undefined) {
  return rate === undefined ? '—' : formatDecimal(rate / 1024) + ' KiB/s'
}

export function formatCPU(load: number | undefined) {
  return load === undefined ? '—' : formatPrecisePercent(load / 100)
}

export function showIdleEvidence(row: IdleInstance) {
  const data = row.evidence
  if (!data) return
  openDetail(translate('ui.case_monitoring_evidence'), () => <DetailFields fields={[
    [translate('ui.instance'), row.id], [translate('ui.provider'), row.provider], [translate('ui.start_time'), timestamp(data.from)], [translate('ui.deadline'), timestamp(data.until)],
    [translate('ui.sample_interval'), formatSeconds(data.period_seconds)],
    [translate('ui.cpu_sample'), data.cpu_samples + ' / ' + data.expected_samples],
    [translate('ui.network_sample'), data.network_samples + ' / ' + data.expected_samples],
    [translate('ui.cpu_peak'), formatCPU(data.cpu_peak_percent)],
    [translate('ui.network_peak'), formatNetwork(data.network_peak_bytes_per_second)],
    [translate('ui.summary_of_evidence'), data.evidence_sha256],
  ]} />)
}
