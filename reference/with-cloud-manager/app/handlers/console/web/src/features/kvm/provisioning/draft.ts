import { translate } from '../../../shared/i18n/runtime'
import { draftSchema, type Draft } from './schema'

export function draftKey(base: string, principal: string) {
  return 'plumego:kvm:provisioning:v1:' + encodeURIComponent(principal) + ':' + base
}

export function readDraft(storageKey: string): Draft | undefined {
  const saved = sessionStorage.getItem(storageKey)
  if (saved === null) return
  try {
    return draftSchema.parse(JSON.parse(saved))
  } catch {
    throw new Error(translate('ui.there_is_an_error_in_the_format_of_the_kvm_application_saved'))
  }
}

export function saveDraft(storageKey: string, draft: Draft) {
  const saved = readDraft(storageKey)
  if (saved && saved.key !== draft.key) throw new Error(translate('ui.creation_applications_pending_for_the_current_project_please_reop'))
  sessionStorage.setItem(storageKey, JSON.stringify(draft))
}

export function clearDraft(storageKey: string, key: string) {
  if (readDraft(storageKey)?.key === key) sessionStorage.removeItem(storageKey)
}
