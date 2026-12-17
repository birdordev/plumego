import { ConsoleRequestError } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import type { UploadCheckpoint, UploadCheckpointStore } from './workspace-upload-checkpoint'
import type { UploadStatus } from './workspace-upload-status'
import { discardWorkspaceUpload, getWorkspaceUpload } from './workspace-uploads'
import { allowsWorkspacePath } from './workspace-write-actions'

export function canDiscardDraft(entry: UploadCheckpoint, status?: UploadStatus) {
  return !entry.recoverUntil && (status?.kind === 'queued' || status?.kind === 'partial' || status?.kind === 'ready' || status?.kind === 'missing')
}

async function discardDraft(target: string, site: WorkspaceSource, entry: UploadCheckpoint, status: UploadStatus,
  store: UploadCheckpointStore, signal: AbortSignal,
) {
  const { id, path, sha256, size } = entry.manifest
  const changed = () => new Error(translate('workspace_files.upload_draft_changed'))
  await store.exclusive(signal, async () => {
    const saved = await store.load(id)
    signal.throwIfAborted()
    if (!saved || !canDiscardDraft(entry, status) || !canDiscardDraft(saved, status) ||
      saved.manifest.id !== id || saved.manifest.path !== path || saved.manifest.sha256 !== sha256 ||
      saved.manifest.size !== size) throw changed()
    if (!allowsWorkspacePath(site, 'upload', path)) throw new Error(translate('workspace_files.path_denied'))
    // 持锁重新核对进度，防止撤销其他标签页刚续传或已提交的草稿。
    const state = await getWorkspaceUpload(target, saved.manifest, signal).catch((failure: unknown) => {
      signal.throwIfAborted()
      if (status.kind === 'missing' && failure instanceof ConsoleRequestError && failure.status === 404) return undefined
      throw failure
    })
    signal.throwIfAborted()
    if (state && (state.submitted || !('offset' in status) || state.next_offset !== status.offset ||
      (status.expires && state.expires_at !== status.expires))) throw changed()
    await discardWorkspaceUpload(target, id, signal, state)
    await store.remove(id)
  })
}

export async function* discardUploadSelection(target: string, site: WorkspaceSource, entries: UploadCheckpoint[],
  statuses: Record<string, UploadStatus>, store: UploadCheckpointStore, signal: AbortSignal,
) {
  for (const [index, entry] of entries.entries()) {
    signal.throwIfAborted()
    const { id, path } = entry.manifest
    try {
      await discardDraft(target, site, entry, statuses[id], store, signal)
      yield { kind: 'discarded' as const, id, path }
    } catch (failure) {
      signal.throwIfAborted()
      yield { kind: 'failed' as const, id, failure, remaining: entries.length - index - 1 }
      return
    }
  }
}
