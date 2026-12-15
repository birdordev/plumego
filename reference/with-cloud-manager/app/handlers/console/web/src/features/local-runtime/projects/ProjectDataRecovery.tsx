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

type RecoveryAPI = ReturnType<typeof defineConnectorPreflight<ProjectReleaseTarget>>

export function ProjectDataRecovery({ connector, project, saved, api, restoring }: {
  connector: string
  project: string
  saved: (operation: LocalOperation) => void
  api: RecoveryAPI
  restoring: boolean
}) {
  const [before, setBefore] = useState('')
  const target = connector + '/native-projects/' + encodeURIComponent(project)
  const result = useResourceRead(target + (before ? '?' + new URLSearchParams({ before }) : ''), readNativeProject)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <ProjectBackupPage key={before} connector={connector} page={result.data.releases}
    before={before} setBefore={setBefore} saved={saved} api={api} restoring={restoring} />
}

function ProjectBackupPage({ connector, page, before, setBefore, saved, api, restoring }: {
  connector: string
  page: { items: LocalOperation[]; next?: string }
  before: string
  setBefore: (cursor: string) => void
  saved: (operation: LocalOperation) => void
  api: RecoveryAPI
  restoring: boolean
}) {
  const eligible = useMemo(() => page.items.flatMap((operation) => {
    const snapshot = operation.receipt?.project_data_backup
    return operation.plan.action === 'backup-data' && operation.status === 'succeeded' &&
      operation.write_authorized_at && snapshot ? [{ operation, snapshot }] : []
  }), [page])
  return <>
    {eligible.length ? <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
      option={(target) => target.version}
      fields={(_, disabled) => <><label>{translate('project_data_reclaim.backup')}
        <select name="backup" defaultValue="" required disabled={disabled}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {eligible.map(({ operation, snapshot }) => <option key={operation.id} value={operation.id}>
            {dateText(operation.created_at)} · {snapshot.id}
          </option>)}
        </select>
      </label>{restoring && <label>{translate('project_data_restore.reference')}
        <input type="datetime-local" name="reference" required disabled={disabled} />
      </label>}</>}
      extraInput={(form) => {
        const selected = eligible.find(({ operation }) => operation.id === form.get('backup'))
        if (!selected) throw new Error(translate('project_data_reclaim.no_backups'))
        const source = { operation: selected.operation.id, snapshot: selected.snapshot }
        if (!restoring) return { data_reclaim: source }
        const reference = new Date(String(form.get('reference') ?? ''))
        if (!Number.isFinite(reference.getTime()) || reference.getTime() > Date.now()) {
          throw new Error(translate('project_data_restore.invalid_reference'))
        }
        return { data_restore: { source, reference_at: reference.toISOString() } }
      }}
      labels={{
        title: restoring ? translate('project_data_restore.action') : translate('project_data_reclaim.action'),
        empty: restoring ? translate('project_data_restore.no_targets') : translate('project_data_reclaim.no_targets'),
        target: translate('delivery.project_release_target'),
        prepare: restoring ? translate('project_data_restore.preflight') : translate('project_data_reclaim.preflight'),
        waiting: translate('delivery.project_service_waiting'),
        ineligible: restoring ? translate('project_data_restore.ineligible') : translate('project_data_reclaim.ineligible'),
        unavailable: translate('delivery.project_service_unavailable'),
      }} /> : <p role="status">{translate('project_data_reclaim.no_backups')}</p>}
    {before && <button type="button" onClick={() => setBefore('')}>{translate('ui.back_to_first_page')}</button>}
    {page.next && <button type="button" onClick={() => setBefore(page.next ?? '')}>{translate('ui.next_page')}</button>}
  </>
}
