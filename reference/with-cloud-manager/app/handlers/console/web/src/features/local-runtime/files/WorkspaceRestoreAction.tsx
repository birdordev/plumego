import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { translate } from '@/shared/i18n/runtime'
import { listWorkspaces } from './api'
import { allowsWorkspacePath } from './workspace-write-actions'
import { allowsWorkspaceRead } from './workspace-read-paths'

export function WorkspaceRestoreAction({ target, workspace, generation, path, busy, restore }: {
  target: string; workspace: string; generation?: string; path?: string; busy: boolean; restore: () => Promise<void>
}) {
  const state = useMonitorRead(target, listWorkspaces, 20_000)
  if (state?.failed) return <p role="alert">{requestErrorMessage(state.error)}</p>
  const site = state?.data?.items.find((item) => item.name === workspace && item.generation === generation)
  if (!site || !path || !allowsWorkspaceRead(site, path) || !allowsWorkspacePath(site, 'restore', path)) return null
  return <button type="button" disabled={busy} onClick={() => void restore()}>
    {translate('workspace_files.recycle_restore')}
  </button>
}
