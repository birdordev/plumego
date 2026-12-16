import { translate } from '@/shared/i18n/runtime'
import { readWorkspaceDigestInfo, type WorkspaceSource } from './api'
import { workspaceFileBatchLimit, type DownloadItem } from './workspace-download-batch'

export function addWorkspaceFiles(selected: DownloadItem[], candidates: DownloadItem[]) {
  const files = new Map(selected.map((item) => [item.path, item]))
  for (const item of candidates) {
    if (files.size >= workspaceFileBatchLimit) break
    if (!files.has(item.path)) files.set(item.path, item)
  }
  return [...files.values()]
}

export function workspaceSelectionState(selected: DownloadItem[], page: DownloadItem[]) {
  const current = new Map(page.map(({ path, size }) => [path, size]))
  const paths = new Set(selected.map(({ path }) => path))
  const visible = selected.filter(({ path }) => current.has(path))
  const available = page.filter(({ path }) => !paths.has(path))
  return {
    hidden: selected.length - visible.length,
    changed: visible.some(({ path, size }) => current.get(path) !== size),
    bytes: selected.reduce((total, file) => total + file.size, 0),
    pending: available.slice(0, workspaceFileBatchLimit - selected.length),
    withoutPage: selected.filter(({ path }) => !current.has(path)),
  }
}

export async function verifySelectedFile(target: string, site: WorkspaceSource, file: DownloadItem, signal: AbortSignal,
  read = readWorkspaceDigestInfo) {
  const result = await read(target, site, file.path, signal)
  if (result.size !== undefined && result.size !== file.size) throw new Error(translate('workspace_files.selection_changed'))
  return result
}
