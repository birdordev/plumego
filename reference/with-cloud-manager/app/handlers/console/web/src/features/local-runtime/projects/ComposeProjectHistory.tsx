import { useMemo, useState } from 'react'
import { z } from 'zod'
import { request } from '@/features/session/client'
import { sessionSnapshot } from '@/features/session/store'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { localOperationPage, type LocalOperation } from '../delivery/api'
import { operationActionLabel, operationReceiptLabel, operationStatuses } from '../delivery/labels'
import { OperationReview } from '../delivery/OperationReview'
import { ComposeCatalogPanel } from '../delivery/compose/ComposeCatalogPanel'
import { readComposeCatalogManifest, readComposeVolumeCatalogManifest, type ManagedContainerRuntime } from '../delivery/compose-catalog'
import { dateText } from '../format'

const page = localOperationPage.extend({ next: z.string().regex(/^[a-f0-9]{64}\.[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$/u).optional() })

function readHistory(target: string, signal: AbortSignal) {
  return request(target, { signal }, page)
}

type ComposeProject = { project: string; runtime: ManagedContainerRuntime; engine: string }

export function composeOperationProject({ plan }: LocalOperation): ComposeProject | undefined {
  if (plan.kind === 'compose') {
    const manifest = readComposeCatalogManifest(plan.manifest)
    if (manifest) return { project: manifest.target.project, runtime: manifest.target.runtime, engine: manifest.resolved.engine_sha256 }
  }
  if (plan.kind === 'compose-volume') {
    const manifest = readComposeVolumeCatalogManifest(plan.manifest)
    if (manifest) return { project: manifest.target.project, runtime: manifest.target.runtime, engine: manifest.engine_sha256 }
  }
}

export function ComposeProjectHistory({ connector, project, runtime, engine }: ComposeProject & { connector: string }) {
  const [expanded, setExpanded] = useState(false)
  return <section>
    <button type="button" aria-expanded={expanded} onClick={() => setExpanded((value) => !value)}>
      {translate('delivery.project_release_history')}
    </button>
    {expanded && <ComposeOperationPage connector={connector} project={project} runtime={runtime} engine={engine} />}
  </section>
}

export function ComposeOperationPage({ connector, project, runtime, engine }: ComposeProject & { connector: string }) {
  const [before, setBefore] = useState('')
  const [revision, refresh] = useState(0)
  const [operation, select] = useState<LocalOperation>()
  const [showCatalog, setShowCatalog] = useState(false)
  const projectScope = useMemo(() => ({ project, runtime, engine_sha256: engine }), [project, runtime, engine])
  const params = new URLSearchParams({ runtime, engine_sha256: engine })
  if (before) params.set('before', before)
  const target = connector + '/compose-projects/' + encodeURIComponent(project) + '/operations?' + params
  function changePage(cursor: string) {
    select(undefined)
    setBefore(cursor)
  }
  return <>
    <div className="row-actions">
      {sessionSnapshot()?.project.role === 'admin' &&
        <button type="button" aria-expanded={showCatalog} onClick={() => setShowCatalog((value) => !value)}>
          {translate('delivery.compose_catalog')}
        </button>}
      <button type="button" onClick={() => { select(undefined); refresh((value) => value + 1) }}>{translate('ui.refresh_list')}</button>
      {before && <button type="button" onClick={() => changePage('')}>{translate('ui.back_to_first_page')}</button>}
    </div>
    {showCatalog && <ComposeCatalogPanel connector={connector} projectScope={projectScope} saved={(entry) => {
      setShowCatalog(false)
      setBefore('')
      select(entry)
      refresh((value) => value + 1)
    }} />}
    <ComposeOperationRows key={revision} target={target} select={select} next={changePage} />
    {operation && <OperationReview key={operation.id} target={connector + '/operations'} entry={operation}
      saved={(updated) => { select(updated); refresh((value) => value + 1) }} />}
  </>
}

function ComposeOperationRows({ target, select, next }: {
  target: string; select: (operation: LocalOperation) => void; next: (cursor: string) => void
}) {
  const result = useResourceRead(target, readHistory)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: cursor } = result.data
  return <>
    <ConsoleTable columns={[translate('delivery.operation_id'), translate('pod.release_version'), translate('ui.operation'),
      translate('ui.status'), translate('pod.release_receipt'), translate('pod.created')]}
      rows={items.map((entry) => ({
        key: entry.id,
        cells: [<button type="button" onClick={() => select(entry)}>{entry.id}</button>, entry.plan.version,
          operationActionLabel(entry.plan.kind, entry.plan.action), operationStatuses[entry.status] ?? entry.status,
          entry.receipt ? operationReceiptLabel(entry.plan.kind, entry.receipt.state) : undefined, dateText(entry.created_at)],
      }))} />
    {cursor && <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button>}
  </>
}
