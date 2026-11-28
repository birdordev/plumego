import { translate } from '../../../shared/i18n/runtime'
import { draftSchema, type Draft } from './schema'

export function draftKey(target: string, principal: string) {
  return 'plumego:kvm:evacuation:v1:' + encodeURIComponent(principal) + ':' + target
}

export function readDraft(key: string): Draft | undefined {
  const saved = sessionStorage.getItem(key)
  if (saved === null) return
  try {
    return draftSchema.parse(JSON.parse(saved))
  } catch {
    throw new Error(translate('ui.the_format_of_the_stored_evacuation_request_was_incorrect'))
  }
}

export function saveDraft(key: string, draft: Draft) {
  const saved = readDraft(key)
  if (saved && saved.id !== draft.id) throw new Error(translate('ui.the_host_has_an_evacuation_request_saved_on_this_tab'))
  sessionStorage.setItem(key, JSON.stringify(draftSchema.parse(draft)))
}

export function clearDraft(key: string, id: string) {
  if (readDraft(key)?.id === id) sessionStorage.removeItem(key)
}
