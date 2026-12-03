import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { translate } from '../../../shared/i18n/runtime'
import { request } from '../../session/client'
import { closeEvidenceSchema, closeManifestSchema } from './schema'

export type CloseScope = { base: string; tenant: string; project: string }

export async function verifyProjectClose(file: File, scope: CloseScope, signal: AbortSignal) {
  if (file.size > 1024 * 1024) throw new Error(translate('ui.billing_close_manifest_too_large'))
  const bytes = await file.arrayBuffer()
  const { raw, manifest } = readManifest(bytes)
  if (manifest.tenant !== scope.tenant || manifest.project !== scope.project) {
    throw new Error(translate('ui.billing_close_wrong_project'))
  }
  signal.throwIfAborted()
  const digest = await crypto.subtle.digest('SHA-256', bytes)
  const hash = Array.from(new Uint8Array(digest), (byte) => byte.toString(16).padStart(2, '0')).join('')
  const report = await request(scope.base + '/billing/close-verification', { method: 'POST', body: raw, signal }, closeEvidenceSchema)
  if (report.manifest_sha256 !== hash || report.tenant !== scope.tenant || report.project !== scope.project ||
      report.period !== manifest.period || report.source !== manifest.source || Boolean(report.allocation) !== (manifest.version === 2)) {
    throw new Error(translate('ui.billing_close_evidence_mismatch'))
  }
  return report
}

function readManifest(bytes: ArrayBuffer) {
  try {
    const raw = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
    const manifest = closeManifestSchema.parse(JSON.parse(raw))
    return { raw, manifest }
  } catch {
    throw new Error(translate('ui.billing_close_invalid_manifest'))
  }
}

export function closeErrorMessage(error: unknown) {
  if (error instanceof ConsoleRequestError) {
    if (error.status === 400) return translate('ui.billing_close_invalid_manifest')
    if (error.status === 413) return translate('ui.billing_close_manifest_too_large')
    if (error.status === 422) return translate('ui.billing_close_use_cli')
    if (error.status === 429) return translate('ui.billing_close_busy')
  }
  return requestErrorMessage(error)
}
