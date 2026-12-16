import { DetailFields } from '@/shared/components/DetailFields'
import { formatNumber } from '@/shared/display/number'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'

function measurement(observed: number, maximum: number) {
  const actual = formatNumber(observed)
  const target = formatNumber(maximum)
  return observed <= maximum
    ? translate('delivery.recovery_within_objective', actual, target)
    : translate('delivery.recovery_exceeds_objective', actual, target)
}

type Evidence = {
  observed_rpo_ms: number
  observed_rto_ms: number
  max_rpo_ms: number
  max_rto_ms: number
  recovery_point_at: string
  read_back_at: string
  file_sample_sha256?: string
  tree_sha256?: string
  row_sample_sha256?: string
}

export function RecoveryEvidence({ evidence }: { evidence: Evidence }) {
  return <section>
    <h4>{translate('delivery.recovery_evidence')}</h4>
    <DetailFields fields={[
      [translate('delivery.recovery_observed_rpo'), measurement(evidence.observed_rpo_ms, evidence.max_rpo_ms)],
      [translate('delivery.recovery_observed_rto'), measurement(evidence.observed_rto_ms, evidence.max_rto_ms)],
      [translate('delivery.recovery_data_time'), <time dateTime={evidence.recovery_point_at} title={evidence.recovery_point_at}>{dateText(evidence.recovery_point_at)}</time>],
      [translate('delivery.recovery_readback_time'), <time dateTime={evidence.read_back_at} title={evidence.read_back_at}>{dateText(evidence.read_back_at)}</time>],
      ...(evidence.tree_sha256 ? [[translate('delivery.recovery_tree_digest'), <code>{evidence.tree_sha256}</code>]] as const : []),
      ...(evidence.file_sample_sha256 ? [[translate('delivery.recovery_file_digest'), <code>{evidence.file_sample_sha256}</code>]] as const : []),
      ...(evidence.row_sample_sha256 ? [[translate('delivery.recovery_row_digest'), <code>{evidence.row_sample_sha256}</code>]] as const : []),
    ]} />
  </section>
}
