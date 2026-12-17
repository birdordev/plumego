import { translate } from '@/shared/i18n/runtime'
import type { WorkspaceSource } from './api'
import { newUploadCheckpoint, type UploadCheckpoint, type UploadCheckpointStore } from './workspace-upload-checkpoint'
import { prepareWorkspaceUpload, registerUploadQueue, sendWorkspaceUpload, type UploadDraft } from './workspace-uploads'

export const workspaceUploadBatchLimit = 20

export type QueuedUpload = {
  file: File
  checkpoint?: UploadCheckpoint
  offset: number
  complete?: boolean
  error?: string
}

const basename = (value: UploadCheckpoint) => value.manifest.path.split('/').at(-1)!

export function canResumeBatch(saved: UploadCheckpoint[]) {
  return saved.length > 0 && saved.length <= workspaceUploadBatchLimit &&
    !saved.some((value) => value.recoverUntil) && new Set(saved.map(basename)).size === saved.length
}

export function queueWorkspaceUploads(files: FileList | readonly File[], saved?: UploadCheckpoint[]): QueuedUpload[] {
  const selected = Array.from(files)
  const byName = new Map(selected.map((file) => [file.name, file]))
  if (selected.length > workspaceUploadBatchLimit || byName.size !== selected.length) {
    throw new Error(translate('workspace_files.upload_batch_invalid', workspaceUploadBatchLimit))
  }
  if (!saved) return selected.map((file) => ({ file, offset: 0 }))
  if (saved.length !== selected.length || !canResumeBatch(saved)) {
    throw new Error(translate('workspace_files.upload_batch_mismatch'))
  }
  return saved.map((checkpoint) => {
    const file = byName.get(basename(checkpoint))
    if (!file || file.size !== checkpoint.manifest.size) throw new Error(translate('workspace_files.upload_batch_mismatch'))
    return { file, checkpoint, offset: 0 }
  })
}

function checkDraft(value: UploadCheckpoint | undefined, upload: UploadDraft): asserts value is UploadCheckpoint {
  const now = value?.manifest
  const expected = upload.manifest
  if (!value || !now || value.recoverUntil || value.expiresAt <= Date.now() ||
    now.id !== expected.id || now.path !== expected.path || now.size !== expected.size || now.sha256 !== expected.sha256 ||
    now.workspace !== expected.workspace || now.generation !== expected.generation || now.key_sha256 !== expected.key_sha256) {
    throw new Error(translate('workspace_files.upload_draft_changed'))
  }
}

export async function prepareUploadBatch(target: string, site: WorkspaceSource, directory: string, entries: QueuedUpload[],
  store: UploadCheckpointStore, signal: AbortSignal, preparing: (index: number) => void,
) {
  const uploads: UploadDraft[] = []
  for (const [index, entry] of entries.entries()) {
    signal.throwIfAborted()
    preparing(index)
    const previous = entry.checkpoint?.manifest
    const folder = previous ? previous.path.split('/').slice(0, -1).join('/') || '.' : directory
    uploads.push(await prepareWorkspaceUpload(target, site, folder, entry.file, signal, previous))
  }
  // 先验证所有原文件，再一次性登记整批断点。哈希计算不占用跨标签页的传输锁。
  return store.exclusive(signal, async () => {
    if (entries.every((entry) => !entry.checkpoint)) {
      const drafts = uploads.map(({ manifest }) => newUploadCheckpoint(manifest))
      if (!await store.addBatch(drafts)) throw new Error(translate('workspace_files.upload_checkpoint_warning'))
      return uploads.map((upload, index) => ({ upload, checkpoint: drafts[index] }))
    }
    const saved = new Map((await store.list()).map((value) => [value.manifest.id, value]))
    return uploads.map((upload) => {
      const checkpoint = saved.get(upload.manifest.id)
      checkDraft(checkpoint, upload)
      return { upload, checkpoint }
    })
  })
}

export async function persistUploadQueue(target: string, uploads: UploadDraft[], store: UploadCheckpointStore,
  signal: AbortSignal,
) {
  await store.exclusive(signal, async () => {
    const saved = new Map((await store.list()).map((value) => [value.manifest.id, value]))
    for (const upload of uploads) checkDraft(saved.get(upload.manifest.id), upload)
    await registerUploadQueue(target, uploads.map(({ manifest }) => manifest), signal)
  })
}

export async function transferQueuedUpload(upload: UploadDraft, store: UploadCheckpointStore, signal: AbortSignal,
  update: (state: Partial<QueuedUpload>) => void,
) {
  await store.exclusive(signal, async () => {
    const saved = await store.load(upload.manifest.id)
    signal.throwIfAborted()
    checkDraft(saved, upload)
    let checkpoint = saved
    await sendWorkspaceUpload(upload, async (offset, expiresAt) => {
      if (checkpoint.expiresAt !== expiresAt) {
        checkpoint = { ...checkpoint, expiresAt }
        if (!await store.write(checkpoint)) throw new Error(translate('workspace_files.upload_checkpoint_warning'))
        update({ checkpoint })
      }
      update({ offset })
    }, signal)
    update({ complete: true })
  })
}
