import { translate } from '../../../shared/i18n/runtime'
import { attemptSchema, type Attempt } from './schema'

export function migrationKey(target: string, principal: string) {
  return 'plumego:kvm:cold-migration:v1:' + encodeURIComponent(principal) + ':' + target
}

export function readAttempt(key: string): Attempt | undefined {
  const stored = sessionStorage.getItem(key)
  if (stored === null) return
  try {
    return attemptSchema.parse(JSON.parse(stored))
  } catch {
    throw new Error(translate('ui.there_was_an_error_in_the_format_of_the_stored_cold_migration_req'))
  }
}

export function saveAttempt(key: string, attempt: Attempt) {
  const previous = readAttempt(key)
  if (previous && previous.id !== attempt.id) throw new Error(translate('ui.the_virtual_machine_has_an_application_to_save_this_tab'))
  sessionStorage.setItem(key, JSON.stringify(attempt))
}

export function clearAttempt(key: string, id: string) {
  if (readAttempt(key)?.id === id) sessionStorage.removeItem(key)
}
