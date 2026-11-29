import { translate } from '../../../shared/i18n/runtime'

const failureLabels = new Map<string, () => string>([
  ['cursor_loop', () => translate('ui.schedule_failure_cursor_loop')],
  ['expired_cursor', () => translate('ui.schedule_failure_expired_cursor')],
  ['unauthorized', () => translate('ui.schedule_failure_unauthorized')],
  ['throttled', () => translate('ui.schedule_failure_throttled')],
  ['transient', () => translate('ui.schedule_failure_transient')],
  ['invalid_response', () => translate('ui.schedule_failure_invalid_response')],
  ['unsupported', () => translate('ui.schedule_failure_unsupported')],
  ['stale_scope', () => translate('ui.schedule_failure_stale_scope')],
  ['deadline_exceeded', () => translate('ui.schedule_failure_deadline_exceeded')],
])

export function scheduleFailureLabel(reason: string) {
  return failureLabels.get(reason)?.() ?? translate('ui.schedule_failure_execution_failed')
}
