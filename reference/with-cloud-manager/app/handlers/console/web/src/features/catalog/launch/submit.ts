import { submitProjectOperation } from '@/features/operations/forms/admission'
import { notifyCatalogRetry, removeCatalogAttempt, type LaunchAttempt } from './attempts'

export async function sendCatalogLaunch(attempt: LaunchAttempt) {
  try {
    const receipt = await submitProjectOperation(attempt.project, attempt)
    removeCatalogAttempt(attempt)
    return receipt
  } finally {
    notifyCatalogRetry()
  }
}
