import { useEffect, useRef, useState } from 'react'
import { canExecute } from '@/features/session/project'
import { sessionSnapshot } from '@/features/session/store'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { OperationReview } from '../delivery/OperationReview'
import { SubmitPlan } from '../delivery/SubmitPlan'
import type { LocalOperation } from '../delivery/api'
import { operationActionLabel, operationReceiptLabel, operationStatuses } from '../delivery/labels'
import { dateText } from '../format'
import { ProjectProtection } from './ProjectProtection'
import { ReleaseComparison } from './ReleaseComparison'
import { successfulRelease, type SuccessfulRelease } from './release-comparison'
import { historyRollback, type HistoryRollback } from './history-rollback'
import { readNativeProject } from './api'
import { ObservationAge, observedProjectState, projectStartupLabel } from './observation'
import type { ProjectObservation } from './schema'
import { ProjectReleasePreflight, type ProjectPreflightMode } from './ProjectReleasePreflight'
import { ProjectDiagnostics } from './ProjectDiagnostics'

export function ProjectDetail({ connector, project, close, initialEntry }: {
  connector: string; project: string; close: () => void; initialEntry?: LocalOperation;
}) {
  const target = connector + '/native-projects/' + encodeURIComponent(project)
  const operations = connector + '/operations'
  const [base, setBase] = useState<SuccessfulRelease>()
  const [comparison, compare] = useState<SuccessfulRelease>()
  const [before, setBefore] = useState('')
  const [revision, refresh] = useState(0)
  const [entry, select] = useState<LocalOperation | undefined>(initialEntry)
  const [preflight, setMode] = useState<ProjectPreflightMode>()
  const [rollback, setRollback] = useState<HistoryRollback>()
  const preflightPanel = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (rollback) preflightPanel.current?.focus()
  }, [rollback])

  function showPreflight(mode?: ProjectPreflightMode) {
    setRollback(undefined)
    setMode(mode)
  }

  function saved(submitted: LocalOperation) {
    showPreflight(undefined)
    setBefore('')
    select(submitted)
    refresh((value) => value + 1)
  }

  function reload() {
    select(undefined)
    if (rollback) showPreflight(undefined)
    refresh((value) => value + 1)
  }

  function changePage(cursor: string) {
    select(undefined)
    if (rollback) showPreflight(undefined)
    setBefore(cursor)
  }

  return <section>
    <h3>{project}</h3>
    <div className="row-actions">
      <button type="button" onClick={close}>{translate('delivery.project_back')}</button>
      <button type="button" onClick={reload}>{translate('ui.refresh_list')}</button>
      {sessionSnapshot()?.project.role === 'admin' && <>
        <button type="button" aria-expanded={preflight === 'release'}
          onClick={() => showPreflight(preflight === 'release' ? undefined : 'release')}>{translate('delivery.project_release_workbench')}</button>
        <button type="button" aria-expanded={preflight === 'service'}
          onClick={() => showPreflight(preflight === 'service' ? undefined : 'service')}>{translate('delivery.project_service_workbench')}</button>
        <button type="button" aria-expanded={preflight === 'retire'}
          onClick={() => showPreflight(preflight === 'retire' ? undefined : 'retire')}>{translate('project_retirement.action')}</button>
        <button type="button" aria-expanded={preflight === 'reclaim'}
          onClick={() => showPreflight(preflight === 'reclaim' ? undefined : 'reclaim')}>{translate('project_reclaim.action')}</button>
        <button type="button" aria-expanded={preflight === 'backup-data'}
          onClick={() => showPreflight(preflight === 'backup-data' ? undefined : 'backup-data')}>{translate('project_data_backup.action')}</button>
        <button type="button" aria-expanded={preflight === 'reclaim-data'}
          onClick={() => showPreflight(preflight === 'reclaim-data' ? undefined : 'reclaim-data')}>{translate('project_data_reclaim.action')}</button>
        <button type="button" aria-expanded={preflight === 'restore-data'}
          onClick={() => showPreflight(preflight === 'restore-data' ? undefined : 'restore-data')}>{translate('project_data_restore.action')}</button>
        <button type="button" aria-expanded={preflight === 'seed-data'}
          onClick={() => showPreflight(preflight === 'seed-data' ? undefined : 'seed-data')}>{translate('project_data_seed.action')}</button>
      </>}
      {before && <button type="button" onClick={() => changePage('')}>{translate('ui.back_to_first_page')}</button>}
    </div>
    {preflight && <div ref={preflightPanel} tabIndex={-1}>
      <ProjectReleasePreflight key={project + preflight + (rollback?.operation ?? '')}
        rollback={rollback} connector={connector} project={project} mode={preflight} saved={saved} />
    </div>}
    {canExecute() && <details>
      <summary>{translate('delivery.submit')}</summary>
      <SubmitPlan target={operations} project={project} saved={saved} />
    </details>}
    {base && <ReleaseComparison base={base} candidate={comparison} clear={() => {
      setBase(undefined)
      compare(undefined)
    }} />}
    <ProjectReleasePage base={base} choose={(release) => {
      if (!base) setBase(release)
      else compare(release)
    }} key={revision + ':' + before}
      target={target + (before ? '?' + new URLSearchParams({ before }) : '')}
      admin={sessionSnapshot()?.project.role === 'admin'} logs={target + '/logs'}
      project={project} select={select} next={changePage} rollback={(ref) => {
        select(undefined)
        setMode('release')
        setRollback(ref)
      }} />
    {entry && <OperationReview key={entry.id} target={operations} entry={entry} saved={(updated) => {
      if (rollback) showPreflight(undefined)
      select(updated)
      refresh((value) => value + 1)
    }} />}
  </section>
}

function ProjectReleasePage({ base, choose, target, admin, logs, select, next, project, rollback }: {
  base?: SuccessfulRelease; choose: (release: SuccessfulRelease) => void;
  project: string; rollback: (ref: HistoryRollback) => void;
  target: string; admin: boolean; logs: string; select: (operation: LocalOperation) => void; next: (cursor: string) => void;
}) {
  const result = useResourceRead(target, readNativeProject)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { name, observation, connector_status, observed_at, lifecycle_state, releases } = result.data
  function versionCell(entry: LocalOperation) {
    const release = name === project ? successfulRelease(entry, project) : undefined
    const ref = admin && connector_status === 'online' && !lifecycle_state && name === project
      ? historyRollback(entry, project, observation) : undefined
    return <>{entry.plan.version ?? '—'} {release && <button type="button" disabled={base?.id === release.id}
      onClick={() => choose(release)}>
      {base ? translate('delivery.compare_release') : translate('delivery.compare_base')}
    </button>} {ref && <button type="button" onClick={() => rollback(ref)}>
      {translate('delivery.history_rollback', ref.version)}
    </button>}</>
  }
  return <>
    {observation && <ObservationAge status={connector_status} observedAt={observed_at} />}
    <DetailFields fields={[
      [translate('ui.status'), lifecycle_state ? lifecycleLabels[lifecycle_state]() : observedProjectState(observation)],
      [translate('delivery.project_current_version'), observation?.current_version ?? '—'],
      [translate('host_service.boot_status'), projectStartupLabel(observation?.startup)],
    ]} />
    <ProjectProtection data={result.data.protection} name={name} />
    {observation && <ProjectVersions observation={observation} />}
    {admin && connector_status === 'online' && observation?.log_revision &&
      <ProjectDiagnostics key={observation.log_revision} path={logs} revision={observation.log_revision} />}
    <h4>{translate('delivery.project_release_history')}</h4>
    {releases.items.length ? <ConsoleTable columns={[
      translate('delivery.operation_id'), translate('pod.release_version'), translate('ui.operation'),
      translate('ui.status'), translate('pod.release_receipt'), translate('pod.created'),
    ]}
      rows={releases.items.map((entry) => ({
        key: entry.id,
        cells: [<button type="button" onClick={() => select(entry)}>{entry.id}</button>, versionCell(entry),
          operationActionLabel(entry.plan.kind, entry.plan.action), operationStatuses[entry.status] ?? entry.status,
          entry.receipt ? operationReceiptLabel(entry.plan.kind, entry.receipt.state) : '—', dateText(entry.created_at)],
      }))} /> : <p>{translate('delivery.project_no_releases')}</p>}
    {releases.next && <button type="button" onClick={() => next(releases.next ?? '')}>{translate('ui.next_page')}</button>}
  </>
}

const lifecycleLabels = {
  retired: () => translate('project_retirement.retired'),
  reclaimed: () => translate('project_reclaim.reclaimed'),
  data_reclaimed: () => translate('project_data_reclaim.complete'),
}

function ProjectVersions({ observation }: { observation: ProjectObservation }) {
  return <>
    <h4>{translate('delivery.project_registered_versions')}</h4>
    <ConsoleTable columns={[translate('pod.release_version'), translate('delivery.project_runtime'), translate('delivery.project_unit_digest')]}
      rows={observation.versions.map(({ version, runtime, fragment_sha256 }) => ({
        key: version,
        cells: [version, runtime, <code>{fragment_sha256}</code>],
      }))} />
  </>
}
