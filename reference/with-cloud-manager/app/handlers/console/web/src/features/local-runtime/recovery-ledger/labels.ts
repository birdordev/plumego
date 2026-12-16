import { translate } from '@/shared/i18n/runtime'
import { operationKindLabel, operationStatuses } from '../delivery/labels'
import type { RecoveryEntry, RecoveryOutcome } from './api'

const outcomes: Record<RecoveryOutcome, () => string> = {
  met: () => translate('recovery_ledger.objectives_met'),
  missed: () => translate('delivery.recovery_objectives_missed'),
  missed_rpo: () => translate('recovery_ledger.missed_rpo'),
  missed_rto: () => translate('recovery_ledger.missed_rto'),
  missed_both: () => translate('recovery_ledger.missed_both'),
  overdue: () => translate('recovery_ledger.overdue'),
  reconciliation: () => translate('recovery_ledger.reconciliation'),
  pending: () => translate('recovery_ledger.awaiting_readback'),
  unmeasured: () => translate('recovery_ledger.missing_readback'),
  unbudgeted: () => translate('recovery_ledger.no_objectives'),
}

export function recoveryOutcomeLabel(outcome: RecoveryOutcome) {
  return outcomes[outcome]()
}

export function recoveryEntryOutcome(entry: RecoveryEntry): RecoveryOutcome {
  if (!entry.budget) return 'unbudgeted'
  if (entry.measurement?.objectives_met === true) return 'met'
  if (entry.measurement?.objectives_met === false) return 'missed'
  return entry.status === 'requested' || entry.status === 'approved' ||
    entry.status === 'claimed' || entry.status === 'uncertain' ? 'pending' : 'unmeasured'
}

export function recoveryBreach(entry: RecoveryEntry) {
  const { budget, measurement } = entry
  if (!budget || measurement?.objectives_met !== false) return
  const rpo = BigInt(measurement.observed_rpo_ms) > BigInt(budget.max_rpo_ms)
  const rto = BigInt(measurement.observed_rto_ms) > BigInt(budget.max_rto_ms)
  if (rpo && rto) return 'missed_both'
  if (rpo) return 'missed_rpo'
  if (rto) return 'missed_rto'
}

export function recoveryKindLabel(kind: RecoveryEntry['kind']) {
  if (kind === 'site-postgres-stream-restore') return translate('recovery_ledger.postgres_stream')
  return operationKindLabel(kind)
}

export function recoveryStatusLabel(status: RecoveryEntry['status']) {
  return operationStatuses[status] ?? status
}
