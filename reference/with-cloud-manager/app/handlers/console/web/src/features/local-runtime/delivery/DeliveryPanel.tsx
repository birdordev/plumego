import { useState } from 'react'
import { sessionSnapshot } from '@/features/session/store'
import { canExecute } from '@/features/session/project'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { ProjectInventory } from '../projects/ProjectInventory'
import { readOperations, type LocalOperation } from './api'
import { operationActionLabel, operationStatuses } from './labels'
import { OperationReview } from './OperationReview'
import { SubmitPlan } from './SubmitPlan'
import { SiteCatalog } from './SiteCatalog'
import { PodmanPanel } from './podman/PodmanPanel'

export function DeliveryPanel({ connector, observedAt }: { connector: string; observedAt?: string }) {
  const target = connector + '/operations'
  const [after, setAfter] = useState('')
  const [revision, setRevision] = useState(0)
  const [entry, select] = useState<LocalOperation>()
  const [podman, showPodman] = useState(false)
  const [projectView, showProjects] = useState<{ name?: string }>()
  function saved(updated: LocalOperation) {
    showPodman(false)
    select(updated)
    setRevision((value) => value + 1)
  }

  if (projectView) return <section>
    <h2>{translate('delivery.title')}</h2>
    <button type="button" onClick={() => showProjects(undefined)}>{translate('delivery.project_back_to_operations')}</button>
    <ProjectInventory connector={connector} initialProject={projectView.name} />
  </section>
  return <section>
    <h2>{translate('delivery.title')}</h2>
    <button type="button" onClick={() => showProjects({})}>{translate('delivery.native_projects')}</button>
    <details><summary>{translate('delivery.site_catalog')}</summary><SiteCatalog connector={connector} observedAt={observedAt} /></details>
    {sessionSnapshot()?.project.role === 'admin' ? <button type="button" aria-expanded={podman}
      onClick={() => showPodman((open) => !open)}>{translate('podman.operations')}</button> : null}
    {podman ? <PodmanPanel connector={connector} saved={saved} /> : null}
    {canExecute() ? <details><summary>{translate('delivery.submit')}</summary><SubmitPlan target={target} saved={saved} /></details> : null}
    <div className="row-actions">
      <button type="button" onClick={() => { select(undefined); setRevision((value) => value + 1) }}>{translate('ui.refresh_list')}</button>
      {after && <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button>}
    </div>
    <Operations key={after + ':' + revision} target={target + (after ? '?' + new URLSearchParams({ after }) : '')}
      select={select} next={setAfter} />
    {entry?.plan.kind === 'site-project-release' &&
      <button type="button" onClick={() => showProjects({ name: entry.plan.target })}>{translate('delivery.project_open')}</button>}
    {entry ? <OperationReview key={entry.id} target={target} entry={entry} saved={(updated) => {
      select((current) => current?.id === entry.id ? updated : current)
      setRevision((value) => value + 1)
    }} /> : null}
  </section>
}

function Operations({ target, select, next }: { target: string; select: (entry: LocalOperation) => void; next: (cursor: string) => void }) {
  const result = useResourceRead(target, readOperations)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <>
    <ConsoleTable columns={[translate('ui.name'), translate('pod.release_target'), translate('ui.operation'), translate('ui.status')]}
      rows={result.data.items.map((entry) => ({
        key: entry.id,
        cells: [<button type="button" onClick={() => select(entry)}>{entry.id}</button>, entry.plan.target,
          operationActionLabel(entry.plan.kind, entry.plan.action), operationStatuses[entry.status] ?? entry.status],
      }))} />
    {result.data.next ? <button type="button" onClick={() => next(result.data.next ?? '')}>{translate('ui.next_page')}</button> : null}
  </>
}
