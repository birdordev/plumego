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

type RecoveryMode = 'reclaim-data' | 'restore-data' | 'seed-data'

type RecoveryAPI = ReturnType<typeof defineConnectorPreflight<ProjectReleaseTarget>>

export function ProjectDataRecovery({ connector, project, saved, api, mode }: {
  connector: string
  project: string
  saved: (operation: LocalOperation) => void
  api: RecoveryAPI
  mode: RecoveryMode
}) {
  const [before, setBefore] = useState('')
  const target = connector + '/native-projects/' + encodeURIComponent(project)
  const result = useResourceRead(target + (before ? '?' + new URLSearchParams({ before }) : ''), readNativeProject)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <ProjectBackupPage key={before} connector={connector} page={result.data.releases}
    before={before} setBefore={setBefore} saved={saved} api={api} mode={mode} />
}

function ProjectBackupPage({ connector, page, before, setBefore, saved, api, mode }: {
  connector: string
  page: { items: LocalOperation[]; next?: string }
  before: string
  setBefore: (cursor: string) => void
  saved: (operation: LocalOperation) => void
  api: RecoveryAPI
  mode: RecoveryMode
}) {
  const seeding = mode === 'seed-data'
  const restoring = mode === 'restore-data'
  const eligible = useMemo(() => page.items.filter((operation) =>
    operation.status === 'succeeded' && operation.write_authorized_at &&
    (seeding ? operation.plan.action === 'restore-data' && operation.receipt?.project_data_restore
      : operation.plan.action === 'backup-data' && operation.receipt?.project_data_backup)), [page, seeding])
  const empty = seeding ? translate('project_data_seed.no_restores') : translate('project_data_reclaim.no_backups')
  return <>
    {eligible.length ? <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
      option={(target) => seeding ? target.seed_prefix ?? target.version : target.version}
      fields={(target, disabled) => <><label>{seeding ? translate('project_data_seed.source') : translate('project_data_reclaim.backup')}
        <select name="backup" defaultValue="" required disabled={disabled}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {eligible.map((operation) => <option key={operation.id} value={operation.id}>
            {dateText(operation.created_at)} · {seeding ? operation.receipt?.project_data_restore?.bundle : operation.receipt?.project_data_backup?.id}
          </option>)}
        </select>
      </label>{seeding && <label>{translate('project_data_seed.project')}
        <input name="newProject" placeholder={target.seed_prefix} maxLength={52} required disabled={disabled} />
      </label>}{restoring && <>
        <label>{translate('project_data_restore.reference')}
          <input type="datetime-local" name="reference" required disabled={disabled} />
        </label>
        <label>{translate('project_data_restore.rpo_limit')}
          <input type="number" name="maxRPO" min={0} max={Number.MAX_SAFE_INTEGER} step={1} disabled={disabled} />
        </label>
        <label>{translate('project_data_restore.rto_limit')}
          <input type="number" name="maxRTO" min={1} max={Number.MAX_SAFE_INTEGER} step={1} disabled={disabled} />
        </label>
      </>}</>}
      extraInput={(form, target) => {
        const selected = eligible.find((operation) => operation.id === form.get('backup'))
        if (!selected) throw new Error(empty)
        if (seeding) {
          const project = String(form.get('newProject') ?? '').trim()
          const proof = selected.receipt?.project_data_restore
          if (!target.seed_prefix || !project.startsWith(target.seed_prefix) || !/^[a-z0-9][a-z0-9-]{0,50}[a-z0-9]$/u.test(project)) {
            throw new Error(translate('project_data_seed.invalid_project'))
          }
          if (!proof) throw new Error(empty)
          return { data_seed: { project, source: { operation: selected.id, plan_sha256: proof.plan_sha256, tree_sha256: proof.tree_sha256 } } }
        }
        const source = { operation: selected.id, snapshot: selected.receipt?.project_data_backup }
        if (!restoring) return { data_reclaim: source }
        const reference = new Date(String(form.get('reference') ?? ''))
        if (!Number.isFinite(reference.getTime()) || reference.getTime() > Date.now()) {
          throw new Error(translate('project_data_restore.invalid_reference'))
        }
        const rpo = String(form.get('maxRPO') ?? '')
        const rto = String(form.get('maxRTO') ?? '')
        const data = { source, reference_at: reference.toISOString() }
        if (rpo === '' && rto === '') return { data_restore: data }
        const max_rpo_ms = Number(rpo)
        const max_rto_ms = Number(rto)
        if (rpo === '' || rto === '' || !Number.isSafeInteger(max_rpo_ms) || max_rpo_ms < 0 ||
            !Number.isSafeInteger(max_rto_ms) || max_rto_ms < 1) {
          throw new Error(translate('project_data_restore.invalid_objectives'))
        }
        return { data_restore: { ...data, objectives: { max_rpo_ms, max_rto_ms } } }
      }}
      labels={{
        title: seeding ? translate('project_data_seed.action') : restoring ? translate('project_data_restore.action') : translate('project_data_reclaim.action'),
        empty: seeding ? translate('project_data_seed.no_targets') : restoring ? translate('project_data_restore.no_targets') : translate('project_data_reclaim.no_targets'),
        target: translate('delivery.project_release_target'),
        prepare: seeding ? translate('project_data_seed.preflight') : restoring ? translate('project_data_restore.preflight') : translate('project_data_reclaim.preflight'),
        waiting: translate('delivery.project_service_waiting'),
        ineligible: seeding ? translate('project_data_seed.ineligible') : restoring ? translate('project_data_restore.ineligible') : translate('project_data_reclaim.ineligible'),
        unavailable: translate('delivery.project_service_unavailable'),
      }} /> : <p role="status">{empty}</p>}
    {before && <button type="button" onClick={() => setBefore('')}>{translate('ui.back_to_first_page')}</button>}
    {page.next && <button type="button" onClick={() => setBefore(page.next ?? '')}>{translate('ui.next_page')}</button>}
  </>
}
