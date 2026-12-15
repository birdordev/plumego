import { translate } from '@/shared/i18n/runtime'
import { operationKindLabel, operationStatuses } from '../delivery/labels'
import type { RecoveryEntry } from './api'

export function recoveryKindLabel(kind: RecoveryEntry['kind']) {
  if (kind === 'site-postgres-stream-restore') return translate('recovery_ledger.postgres_stream')
  return operationKindLabel(kind)
}

export function recoveryStatusLabel(status: RecoveryEntry['status']) {
  return operationStatuses[status] ?? status
}
