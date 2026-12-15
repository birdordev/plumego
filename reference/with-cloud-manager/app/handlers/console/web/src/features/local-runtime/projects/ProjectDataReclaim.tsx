import { useMemo, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import type { LocalOperation } from '../delivery/api'
import { ConnectorPreflightPanel } from '../delivery/ConnectorPreflightPanel'
import { readNativeProject } from './api'
import type { defineConnectorPreflight } from '../delivery/connector-preflight-api'
import type { ProjectReleaseTarget } from './release-schema'

type ReclaimAPI = ReturnType<typeof defineConnectorPreflight<ProjectReleaseTarget>>

export function ProjectDataReclaim({ connector, project, saved, api }: {
  connector: string
  project: string
  saved: (operation: LocalOperation) => void
  api: ReclaimAPI
}) {
  const [before, setBefore] = useState('')
  const target = connector + '/native-projects/' + encodeURIComponent(project)
  const result = useResourceRead(target + (before ? '?' + new URLSearchParams({ before }) : ''), readNativeProject)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <ReclaimBackupPage key={before} connector={connector} page={result.data.releases}
    before={before} setBefore={setBefore} saved={saved} api={api} />
}

function ReclaimBackupPage({ connector, page, before, setBefore, saved, api }: {
  connector: string
  page: { items: LocalOperation[]; next?: string }
  before: string
  setBefore: (cursor: string) => void
  saved: (operation: LocalOperation) => void
  api: ReclaimAPI
}) {
  const eligible = useMemo(() => page.items.flatMap((operation) => {
    const snapshot = operation.receipt?.project_data_backup
    return operation.plan.action === 'backup-data' && operation.status === 'succeeded' &&
      operation.write_authorized_at && snapshot ? [{ operation, snapshot }] : []
  }), [page])
  return <>
    {eligible.length ? <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
      option={(target) => target.version}
      fields={(_, disabled) => <label>{translate('project_data_reclaim.backup')}
        <select name="backup" defaultValue="" required disabled={disabled}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {eligible.map(({ operation, snapshot }) => <option key={operation.id} value={operation.id}>
            {dateText(operation.created_at)} · {snapshot.id}
          </option>)}
        </select>
      </label>}
      extraInput={(form) => {
        const selected = eligible.find(({ operation }) => operation.id === form.get('backup'))
        if (!selected) throw new Error(translate('project_data_reclaim.no_backups'))
        return { data_reclaim: { operation: selected.operation.id, snapshot: selected.snapshot } }
      }}
      labels={{
        title: translate('project_data_reclaim.action'),
        empty: translate('project_data_reclaim.no_targets'),
        target: translate('delivery.project_release_target'),
        prepare: translate('project_data_reclaim.preflight'),
        waiting: translate('delivery.project_service_waiting'),
        ineligible: translate('project_data_reclaim.ineligible'),
        unavailable: translate('delivery.project_service_unavailable'),
      }} /> : <p role="status">{translate('project_data_reclaim.no_backups')}</p>}
    {before && <button type="button" onClick={() => setBefore('')}>{translate('ui.back_to_first_page')}</button>}
    {page.next && <button type="button" onClick={() => setBefore(page.next ?? '')}>{translate('ui.next_page')}</button>}
  </>
}
