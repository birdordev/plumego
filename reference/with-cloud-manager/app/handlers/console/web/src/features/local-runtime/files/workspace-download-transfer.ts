import { translate } from '@/shared/i18n/runtime'
import { workspaceRangeSize, type readWorkspaceRange } from './api'
import type { DownloadCursor } from './workspace-download-checkpoint'

type Range = Awaited<ReturnType<typeof readWorkspaceRange>>
type ReadRange = (offset: number, revision: string | undefined, signal: AbortSignal) => Promise<Range>

const windowSize = 4

export async function transferWorkspaceDownload(state: DownloadCursor, expectedSize: number, read: ReadRange,
  receive: (part: Range) => Promise<void>, signal: AbortSignal,
) {
  signal.throwIfAborted()
  if (state.size !== undefined && state.size !== expectedSize) {
    throw new Error(translate('workspace_files.download_size_changed'))
  }
  if (state.offset === state.size) {
    const current = await read(0, state.revision, signal)
    if (current.size !== state.size || current.revision !== state.revision) {
      throw new Error(translate('workspace_files.invalid_result'))
    }
  }
  const controller = new AbortController()
  const cancel = () => controller.abort(signal.reason)
  signal.addEventListener('abort', cancel, { once: true })
  const pending: Promise<PromiseSettledResult<Range>>[] = []
  let next = state.offset
  let failed = false

  async function fetchPart(offset: number, revision?: string): Promise<PromiseSettledResult<Range>> {
    try {
      const part = await read(offset, revision, controller.signal)
      if (part.size !== expectedSize) throw new Error(translate('workspace_files.download_size_changed'))
      if (part.offset !== offset || (revision !== undefined && part.revision !== revision) ||
          part.body.byteLength !== Math.min(workspaceRangeSize, expectedSize - offset)) {
        throw new Error(translate('workspace_files.download_unavailable'))
      }
      return { status: 'fulfilled', value: part }
    } catch (reason) {
      // 后段先失败时停止预读，仍允许前面的连续分段完成写入。
      failed = true
      return { status: 'rejected', reason }
    }
  }

  try {
    while (state.size === undefined || state.offset < state.size) {
      signal.throwIfAborted()
      // 首段确定版本后再并发。已返回但尚未写入的分段也占用窗口。
      const limit = state.size === undefined ? 1 : windowSize
      while (!failed && pending.length < limit && (state.size === undefined || next < state.size)) {
        pending.push(fetchPart(next, state.revision))
        next += workspaceRangeSize
      }
      const result = await pending.shift()
      signal.throwIfAborted()
      if (!result) throw new Error(translate('workspace_files.download_unavailable'))
      if (result.status === 'rejected') throw result.reason
      const part = result.value
      await receive(part)
      state.revision = part.revision
      state.size = part.size
      state.offset += part.body.byteLength
    }
    signal.throwIfAborted()
  } finally {
    signal.removeEventListener('abort', cancel)
    controller.abort()
    await Promise.all(pending)
  }
}

type SaveFileOptions = FileSystemCreateWritableOptions & { mode: 'exclusive' }
type SaveFilePicker = (options: { suggestedName: string }) => Promise<FileSystemFileHandle>

export function workspaceSaveFilePicker() {
  const picker = (window as Window & { showSaveFilePicker?: SaveFilePicker }).showSaveFilePicker
  return typeof picker === 'function' ? picker.bind(window) : undefined
}

export async function writeWorkspaceDownload(file: FileSystemFileHandle, signal: AbortSignal,
  write: (part: (bytes: Uint8Array<ArrayBuffer>) => Promise<void>) => Promise<void>,
) {
  signal.throwIfAborted()
  const options: SaveFileOptions = { keepExistingData: false, mode: 'exclusive' }
  const writable = await file.createWritable(options)
  try {
    signal.throwIfAborted()
    await write(async (bytes) => {
      signal.throwIfAborted()
      await writable.write(bytes)
    })
    signal.throwIfAborted()
    await writable.close()
  } catch (error) {
    try {
      await writable.abort()
    } catch (cleanupError) {
      console.warn('Workspace download could not close the temporary writable file', cleanupError instanceof DOMException ? cleanupError.name : undefined)
    }
    throw error
  }
}
