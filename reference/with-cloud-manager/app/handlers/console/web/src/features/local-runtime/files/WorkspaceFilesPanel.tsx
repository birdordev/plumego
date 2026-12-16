import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { translate } from '@/shared/i18n/runtime'
import { listWorkspaces } from './api'
import { WorkspaceDirectory } from './WorkspaceDirectory'
import { WorkspaceUploadQuota } from './WorkspaceUploadQuota'
import { allowsWorkspaceWrite } from './workspace-write-actions'
import { WorkspaceOperationHistory } from './history/WorkspaceOperationHistory'
import { WorkspaceSubmissionReceipts } from './WorkspaceSubmissionReceipts'

export function WorkspaceFilesPanel({ connector, canManage }: { connector: string; canManage: boolean }) {
  const target = connector + '/file-workspaces'
  const state = useMonitorRead(target, listWorkspaces, 20_000)
  const [selected, select] = useState('')
  const [quota, showQuota] = useState(false)
  const [history, showHistory] = useState(false)
  const workspaces = state?.data?.items ?? []
  const site = workspaces.find((candidate) => candidate.name === selected) ?? workspaces[0]
  const canSeeHistory = canManage || !!site && ([
    'edit', 'upload', 'copy', 'move', 'archive', 'extract', 'trash', 'restore',
  ] as const).some((action) => allowsWorkspaceWrite(site, action))
  return <section>
    <h3>{translate('workspace_files.title')}</h3>
    <WorkspaceSubmissionReceipts key={connector} connector={connector} scope={target} />
    {canManage ? <button type="button" aria-expanded={quota} onClick={() => showQuota((open) => !open)}>
      {translate('upload_quota.title')}
    </button> : null}
    {canManage && quota ? <WorkspaceUploadQuota /> : null}
    {!state ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {state?.failed ? <p role="alert">{requestErrorMessage(state.error)}</p> : null}
    {state?.data && !site ? <p>{translate('workspace_files.no_workspaces')}</p> : null}
    {site ? <>
      <label>{translate('workspace_files.workspace')}
        <select value={site.name} onChange={(event) => select(event.target.value)}>
          {workspaces.map(({ name }) => <option key={name} value={name}>{name}</option>)}
        </select>
      </label>
      {canSeeHistory ? <button type="button" aria-expanded={history} onClick={() => showHistory((open) => !open)}>
        {translate('workspace_history.title')}
      </button> : null}
      {canSeeHistory && history && <WorkspaceOperationHistory key={target + '/' + site.name} connector={connector} workspace={site.name} />}
      <WorkspaceDirectory key={JSON.stringify([target, site.name, site.generation, site.read_paths, site.write_paths, site.write_actions, site.copy, site.move, site.archive, site.archive_tar_gzip, site.recycle])} target={target} site={site} />
    </> : null}
  </section>
}
