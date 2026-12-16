import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { readOperation } from '@/features/local-runtime/delivery/api'
import { operationActionLabel, operationReceiptLabel, operationStatuses } from '@/features/local-runtime/delivery/labels'
import { OperationReview } from '@/features/local-runtime/delivery/OperationReview'
import { dateText } from '@/features/local-runtime/format'
import { historyActions, historyStatuses, readWorkspaceOperationHistory } from './api'

export function WorkspaceOperationHistory({ connector, workspace }: { connector: string; workspace: string }) {
  const [filters, setFilters] = useState({ q: '', action: '', status: '' })
  const [applied, apply] = useState(filters)
  const [pages, setPages] = useState([''])
  const [selected, select] = useState('')
  const [revision, refresh] = useState(0)
  const query = new URLSearchParams({ workspace })
  for (const [name, value] of Object.entries(applied)) if (value) query.set(name, value)
  const after = pages[pages.length - 1]
  if (after) query.set('after', after)
  const target = connector + '/file-workspaces/operations?' + query.toString()

  return <section>
    <h4>{translate('workspace_history.title')}</h4>
    <form className="row-actions" onSubmit={(event) => {
      event.preventDefault()
      apply({ ...filters, q: filters.q.trim() })
      setPages([''])
      select('')
      refresh((current) => current + 1)
    }}>
      <label>{translate('workspace_history.search')}
        <input type="search" maxLength={512} value={filters.q}
          onChange={(event) => setFilters({ ...filters, q: event.target.value })} />
      </label>
      <label>{translate('ui.operation')}
        <select value={filters.action} onChange={(event) => setFilters({ ...filters, action: event.target.value })}>
          <option value="">{translate('ui.all_operations')}</option>
          {historyActions.map((action) => <option key={action} value={action}>{operationActionLabel('', action)}</option>)}
        </select>
      </label>
      <label>{translate('ui.status')}
        <select value={filters.status} onChange={(event) => setFilters({ ...filters, status: event.target.value })}>
          <option value="">{translate('ui.all_status')}</option>
          {historyStatuses.map((status) => <option key={status} value={status}>{operationStatuses[status]}</option>)}
        </select>
      </label>
      <button type="submit">{translate('workspace_history.apply')}</button>
    </form>
    <WorkspaceOperationResults key={target + ':' + revision} target={target} select={select}
      previous={after ? () => { select(''); setPages((current) => current.slice(0, -1)) } : undefined}
      next={(cursor) => { select(''); setPages((current) => [...current, cursor]) }} />
    {selected && <WorkspaceOperationDetail key={selected + ':' + revision} connector={connector} id={selected}
      saved={(id) => { select(id); refresh((current) => current + 1) }} />}
  </section>
}

function WorkspaceOperationResults({ target, select, previous, next }: {
  target: string; select: (id: string) => void; previous?: () => void; next: (cursor: string) => void
}) {
  const result = useResourceRead(target, readWorkspaceOperationHistory)
  return <>
    {result.state === 'loading' && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {result.state === 'ready' && (result.data.items.length > 0 ?
      <ConsoleTable columns={[translate('delivery.operation_id'), translate('ui.operation'), translate('workspace_history.source'),
        translate('workspace_history.target'), translate('ui.status'), translate('workspace_history.created_at')]}
        rows={result.data.items.map(({ id, kind, action, source, resource, status, receipt_state, created_at }) => ({
          key: id,
          cells: [<button type="button" onClick={() => select(id)}>{id}</button>, operationActionLabel(kind, action),
            source ? <code>{source}</code> : '—', <code>{resource}</code>,
            receipt_state ? <>{operationStatuses[status]} <small>{operationReceiptLabel(kind, receipt_state)}</small></> : operationStatuses[status],
            dateText(created_at)],
        }))} /> : <p>{translate('workspace_history.empty')}</p>)}
    <div className="row-actions">
      {previous && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {result.state === 'ready' && result.data.next &&
        <button type="button" onClick={() => { if (result.data.next) next(result.data.next) }}>{translate('ui.next_page')}</button>}
    </div>
  </>
}

function WorkspaceOperationDetail({ connector, id, saved }: { connector: string; id: string; saved: (id: string) => void }) {
  const target = connector + '/operations'
  const result = useResourceRead(target + '/' + encodeURIComponent(id), readOperation)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <OperationReview key={result.data.id} target={target} entry={result.data} saved={(entry) => saved(entry.id)} />
}
