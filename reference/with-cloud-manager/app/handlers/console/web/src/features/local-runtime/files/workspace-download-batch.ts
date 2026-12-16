import { downloadBlob } from '@/shared/api/download'
import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceRange, workspaceBufferedDownloadLimit, workspaceStreamDownloadLimit, type WorkspaceSource } from './api'
import { emptyDownloadCursor, openDownloadCheckpoint, type DownloadCheckpointStore } from './workspace-download-checkpoint'
import { transferWorkspaceDownload, writeWorkspaceDownload } from './workspace-download-transfer'
import { checkZipNames, writeWorkspaceZip, type ZipSource } from './workspace-download-zip'
import { validWorkspaceTarget } from './workspace-path'
import { allowsWorkspaceRead } from './workspace-read-paths'

export type DownloadItem = { path: string; size: number }
export const workspaceFileBatchLimit = 20
export const zipSizeLimit = 512 * 1024 * 1024
export const zipFilename = 'workspace.zip'

type Batch = {
  target: string; site: WorkspaceSource; items: DownloadItem[]; file?: FileSystemFileHandle
  signal: AbortSignal; progress: (path: string, bytes: number) => void; cacheWarning: () => void
}

export function validateDownloadSelection(site: WorkspaceSource, items: DownloadItem[], limit = zipSizeLimit) {
  const total = items.reduce((sum, item) => sum + item.size, 0)
  if (!items.length || items.length > workspaceFileBatchLimit || total > limit ||
    items.some(({ path, size }) => !Number.isSafeInteger(size) || size < 0 || size > workspaceStreamDownloadLimit ||
      !validWorkspaceTarget(path) || !allowsWorkspaceRead(site, path))) throw new Error(translate('workspace_files.zip_invalid'))
  const ordered = items.slice().sort((a, b) => a.path < b.path ? -1 : a.path > b.path ? 1 : 0)
  const names = ordered.map(({ path }) => path.slice(path.lastIndexOf('/') + 1))
  checkZipNames(names)
  return { ordered, names }
}

export async function downloadWorkspaceBatch(batch: Batch, read = readWorkspaceRange, open = openDownloadCheckpoint) {
  const { target, site, items, file, signal, progress, cacheWarning } = batch
  const { ordered, names } = validateDownloadSelection(site, items, file ? zipSizeLimit : workspaceBufferedDownloadLimit)
  const stores: Array<DownloadCheckpointStore | undefined> = []
  let received = 0
  const sources: ZipSource[] = ordered.map(({ path, size }, index) => ({
    name: names[index], size,
    async copy(write) {
      const store = stores[index]
      let caching = !!store
      if (!store) cacheWarning()
      progress(path, received)
      async function consume(body: Uint8Array<ArrayBuffer>) {
        signal.throwIfAborted()
        await write(body)
        received += body.length
        progress(path, received)
      }
      const state = store ? await store.scan(signal, consume) : emptyDownloadCursor()
      if (!state) throw new Error(translate('workspace_files.download_checkpoint_invalid'))
      if (state.size !== undefined && state.size !== size) throw new Error(translate('workspace_files.download_unavailable'))
      await transferWorkspaceDownload(state, size,
        (offset, revision, signal) => read(target, site, path, offset, revision, signal),
        async (part) => {
          if (part.size !== size) throw new Error(translate('workspace_files.download_unavailable'))
          await consume(part.body)
          if (store && caching) {
            try {
              caching = await store.append(part, part.body, state.expiresAt)
            } catch (error) {
              console.warn('workspace.download.checkpoint.write_failed', error instanceof DOMException ? error.name : undefined)
              caching = false
            }
            if (!caching) cacheWarning()
          }
        }, signal)
    },
  }))

  // 按路径排序加锁，避免不同标签页以相反顺序等待同一批文件。
  async function save(index: number): Promise<void> {
    signal.throwIfAborted()
    if (index < stores.length) {
      const store = stores[index]
      return store ? store.exclusive(signal, () => save(index + 1)) : save(index + 1)
    }
    if (file) {
      await writeWorkspaceDownload(file, signal, (write) => writeWorkspaceZip(sources, write))
    } else {
      const chunks: Uint8Array<ArrayBuffer>[] = []
      await writeWorkspaceZip(sources, async (chunk) => { chunks.push(chunk) })
      signal.throwIfAborted()
      downloadBlob(new Blob(chunks, { type: 'application/zip' }), zipFilename)
    }
    for (const store of stores) {
      try {
        await store?.clear()
      } catch (error) {
        console.warn('workspace.download.checkpoint.clear_failed', error instanceof DOMException ? error.name : undefined)
        cacheWarning()
      }
    }
  }
  try {
    for (const { path } of ordered) {
      signal.throwIfAborted()
      stores.push(await open(target, site, path, signal))
    }
    await save(0)
  } finally {
    for (const store of stores) store?.close()
  }
}
