import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { newUploadCheckpoint, type UploadCheckpoint, type UploadCheckpointStore } from './workspace-upload-checkpoint'
import { prepareWorkspaceUpload, sendWorkspaceUpload } from './workspace-uploads'

export const workspaceUploadBatchLimit = 20

export type QueuedUpload = {
  file: File
  checkpoint?: UploadCheckpoint
  offset: number
  complete?: boolean
  error?: string
}

export function queueWorkspaceUploads(files: FileList | readonly File[]): QueuedUpload[] {
  const selected = Array.from(files)
  if (selected.length > workspaceUploadBatchLimit || new Set(selected.map((file) => file.name)).size !== selected.length) {
    throw new Error(translate('workspace_files.upload_batch_invalid', workspaceUploadBatchLimit))
  }
  return selected.map((file) => ({ file, offset: 0 }))
}

export async function transferQueuedUpload(target: string, site: WorkspaceSource, directory: string, entry: QueuedUpload,
  store: UploadCheckpointStore, signal: AbortSignal, update: (state: Partial<QueuedUpload>) => void,
) {
  await store.exclusive(signal, async () => {
    const saved = entry.checkpoint && await store.load(entry.checkpoint.manifest.id)
    if (entry.checkpoint && !saved) throw new Error(translate('workspace_files.upload_draft_changed'))
    const upload = await prepareWorkspaceUpload(target, site, directory, entry.file, signal, saved?.manifest)
    let checkpoint = saved ?? newUploadCheckpoint(upload.manifest)

    async function persist(value: UploadCheckpoint) {
      if (!await store.write(value)) throw new Error(translate('workspace_files.upload_checkpoint_warning'))
      update({ checkpoint: value })
    }

    if (!saved) await persist(checkpoint)
    signal.throwIfAborted()
    await sendWorkspaceUpload(upload, async (offset, expiresAt) => {
      if (checkpoint.expiresAt !== expiresAt) {
        checkpoint = { ...checkpoint, expiresAt }
        await persist(checkpoint)
      }
      update({ offset })
    }, signal)
    update({ complete: true })
  })
}
