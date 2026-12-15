import { translate } from '@/shared/i18n/runtime'
import { operationKindLabel, operationStatuses } from '../delivery/labels'
import type { RecoveryEntry, RecoveryOutcome } from './api'

const outcomes: Record<RecoveryOutcome, () => string> = {
  met: () => translate('recovery_ledger.objectives_met'),
  missed: () => translate('delivery.recovery_objectives_missed'),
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

export function recoveryKindLabel(kind: RecoveryEntry['kind']) {
  if (kind === 'site-postgres-stream-restore') return translate('recovery_ledger.postgres_stream')
  return operationKindLabel(kind)
}

export function recoveryStatusLabel(status: RecoveryEntry['status']) {
  return operationStatuses[status] ?? status
}
