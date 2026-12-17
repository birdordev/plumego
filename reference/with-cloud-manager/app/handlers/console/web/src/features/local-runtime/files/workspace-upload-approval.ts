import { ConsoleRequestError } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { retainUploadReceipt, type UploadCheckpoint, type UploadCheckpointStore } from './workspace-upload-checkpoint'
import { getWorkspaceUpload, submitWorkspaceUpload } from './workspace-uploads'
import { allowsWorkspacePath } from './workspace-write-actions'

class IncompleteUpload extends Error {}

export async function requestWorkspaceUploadApproval(target: string, site: WorkspaceSource, id: string,
  store: UploadCheckpointStore, signal: AbortSignal,
) {
  return store.exclusive(signal, async () => {
    const saved = await store.load(id)
    signal.throwIfAborted()
    if (!saved) throw new Error(translate('workspace_files.upload_draft_changed'))
    if (!allowsWorkspacePath(site, 'upload', saved.manifest.path)) throw new Error(translate('workspace_files.path_denied'))
    const state = await getWorkspaceUpload(target, saved.manifest, signal).catch((error: unknown) => {
      signal.throwIfAborted()
      if (!saved.recoverUntil && error instanceof ConsoleRequestError && error.status === 404) {
        throw new IncompleteUpload(translate('workspace_files.upload_approval_incomplete'), { cause: error })
      }
      throw error
    })
    signal.throwIfAborted()
    if (!state.submitted) {
      if (state.queued || state.next_offset !== saved.manifest.size) throw new IncompleteUpload(translate('workspace_files.upload_approval_incomplete'))
      if (!await store.write(retainUploadReceipt(saved))) {
        throw new Error(translate('workspace_files.upload_checkpoint_warning'))
      }
      signal.throwIfAborted()
      try {
        await submitWorkspaceUpload(target, id, signal)
      } catch (error) {
        signal.throwIfAborted()
        if (error instanceof ConsoleRequestError && error.status < 500) throw error
        const readBack = await getWorkspaceUpload(target, saved.manifest, signal).catch((failure: unknown) => {
          signal.throwIfAborted()
          throw new AggregateError([error, failure], translate('workspace_files.upload_approval_unconfirmed'))
        })
        if (!readBack.submitted) throw error
      }
    }
    signal.throwIfAborted()
    try {
      await store.remove(id)
      return { id, checkpointRetained: false }
    } catch {
      return { id, checkpointRetained: true }
    }
  })
}

export async function* submitUploadSelection(target: string, site: WorkspaceSource, entries: UploadCheckpoint[],
  store: UploadCheckpointStore, signal: AbortSignal,
) {
  for (const [index, { manifest: { id, path } }] of entries.entries()) {
    signal.throwIfAborted()
    try {
      const receipt = await requestWorkspaceUploadApproval(target, site, id, store, signal)
      yield { kind: 'submitted' as const, receipt: { ...receipt, path } }
    } catch (failure) {
      signal.throwIfAborted()
      // 仅在已确认草稿未传完时跳过。权限、存储或回执状态不明时停止后续写入。
      const pause = !(failure instanceof IncompleteUpload)
      yield { kind: 'failed' as const, id, failure, remaining: pause ? entries.length - index - 1 : 0 }
      if (pause) return
    }
  }
}
