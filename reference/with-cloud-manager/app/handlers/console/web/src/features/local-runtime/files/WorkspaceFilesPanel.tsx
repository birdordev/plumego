import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { translate } from '@/shared/i18n/runtime'
import { listWorkspaces } from './api'
import { WorkspaceDirectory } from './WorkspaceDirectory'
import { WorkspaceUploadQuota } from './WorkspaceUploadQuota'

export function WorkspaceFilesPanel({ connector }: { connector: string }) {
  const target = connector + '/file-workspaces'
  const state = useMonitorRead(target, listWorkspaces, 20_000)
  const [selected, select] = useState('')
  const [quota, showQuota] = useState(false)
  const workspaces = state?.data?.items ?? []
  const site = workspaces.find((candidate) => candidate.name === selected) ?? workspaces[0]
  return <section>
    <h3>{translate('workspace_files.title')}</h3>
    <button type="button" aria-expanded={quota} onClick={() => showQuota((open) => !open)}>
      {translate('upload_quota.title')}
    </button>
    {quota ? <WorkspaceUploadQuota /> : null}
    {!state ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {state?.failed ? <p role="alert">{requestErrorMessage(state.error)}</p> : null}
    {state?.data && !site ? <p>{translate('workspace_files.no_workspaces')}</p> : null}
    {site ? <>
      <label>{translate('workspace_files.workspace')}
        <select value={site.name} onChange={(event) => select(event.target.value)}>
          {workspaces.map(({ name }) => <option key={name} value={name}>{name}</option>)}
        </select>
      </label>
      <WorkspaceDirectory key={target + '/' + site.name + '/' + site.generation} target={target} site={site} />
    </> : null}
  </section>
}
