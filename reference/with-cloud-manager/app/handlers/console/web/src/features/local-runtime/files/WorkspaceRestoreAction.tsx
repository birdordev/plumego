import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { translate } from '@/shared/i18n/runtime'
import { listWorkspaces } from './api'
import { allowsWorkspaceWrite } from './workspace-write-actions'

export function WorkspaceRestoreAction({ target, workspace, generation, busy, restore }: {
  target: string; workspace: string; generation?: string; busy: boolean; restore: () => Promise<void>
}) {
  const state = useMonitorRead(target, listWorkspaces, 20_000)
  if (state?.failed) return <p role="alert">{requestErrorMessage(state.error)}</p>
  const site = state?.data?.items.find((item) => item.name === workspace && item.generation === generation)
  if (!site || !allowsWorkspaceWrite(site, 'restore')) return null
  return <button type="button" disabled={busy} onClick={() => void restore()}>
    {translate('workspace_files.recycle_restore')}
  </button>
}
