import { translate } from '@/shared/i18n/runtime'
import { operationKinds, operationStatuses } from '../delivery/labels'
import type { RecoveryEntry } from './api'

export function recoveryKindLabel(kind: RecoveryEntry['kind']) {
  if (kind === 'site-postgres-stream-restore') return translate('recovery_ledger.postgres_stream')
  return operationKinds[kind] ?? kind
}

export function recoveryStatusLabel(status: RecoveryEntry['status']) {
  return operationStatuses[status] ?? status
}
