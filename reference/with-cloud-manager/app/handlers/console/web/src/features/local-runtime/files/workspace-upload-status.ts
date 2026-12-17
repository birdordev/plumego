import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { UploadCheckpoint } from './workspace-upload-checkpoint'
import { getWorkspaceUpload } from './workspace-uploads'

export type UploadStatus =
  | { kind: 'missing' }
  | { kind: 'error'; message: string }
  | { kind: 'queued' | 'partial' | 'ready' | 'submitted'; offset: number; expires?: string }

export async function readUploadStatuses(target: string, entries: UploadCheckpoint[], signal: AbortSignal,
  report: (id: string, status: UploadStatus) => void, read = getWorkspaceUpload,
) {
  const pending = entries.values()
  async function worker() {
    for (const entry of pending) {
      signal.throwIfAborted()
      const { manifest } = entry
      let result: UploadStatus
      try {
        const state = await read(target, manifest, signal)
        result = {
          kind: state.submitted ? 'submitted' : state.queued ? 'queued' : state.next_offset === manifest.size ? 'ready' : 'partial',
          offset: state.next_offset, expires: state.expires_at,
        }
      } catch (error) {
        signal.throwIfAborted()
        if (error instanceof ConsoleRequestError && error.status === 404) {
          result = entry.recoverUntil
            ? { kind: 'error', message: translate('workspace_files.upload_approval_unconfirmed') }
            : { kind: 'missing' }
        } else {
          result = { kind: 'error', message: requestErrorMessage(error) }
        }
      }
      signal.throwIfAborted()
      report(manifest.id, result)
    }
  }
  await Promise.all(Array.from({ length: Math.min(3, entries.length) }, worker))
}
