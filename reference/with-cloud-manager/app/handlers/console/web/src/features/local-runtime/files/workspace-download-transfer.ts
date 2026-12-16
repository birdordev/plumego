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
  while (state.size === undefined || state.offset < state.size) {
    const { offset, size, revision } = state
    const count = size === undefined ? 1 : Math.min(windowSize, Math.ceil((size - offset) / workspaceRangeSize))
    const parts = await Promise.allSettled(Array.from({ length: count }, (_, i) =>
      read(offset + i * workspaceRangeSize, revision, signal)))
    for (const result of parts) {
      signal.throwIfAborted()
      if (result.status === 'rejected') throw result.reason
      const part = result.value
      if (part.size !== expectedSize) throw new Error(translate('workspace_files.download_size_changed'))
      if (part.offset !== state.offset ||
          state.size !== undefined && (part.size !== state.size || part.revision !== state.revision)) {
        throw new Error(translate('workspace_files.download_unavailable'))
      }
      await receive(part)
      state.revision = part.revision
      state.size = part.size
      state.offset += part.body.byteLength
    }
  }
  signal.throwIfAborted()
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
