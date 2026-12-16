import { useEffect, useRef, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { sessionSnapshot, subscribeSession } from '@/features/session/store'
import { readOperation, type LocalOperation } from '../delivery/api'
import { operationActionLabel, operationReceiptLabel, operationStatuses } from '../delivery/labels'
import { forgetSubmissionReceipt, listSubmissionReceipts, workspaceReceiptsChanged,
  type BatchReceiptTicket, type SubmissionReceiptTicket } from './workspace-submission-receipts'
import { matchesBatchBinding } from './workspace-tracked-batch'

type ReceiptResult = { id: string; operation?: LocalOperation; error?: string }

async function checkReceipt(connector: string, ticket: SubmissionReceiptTicket, id: string, signal: AbortSignal,
  binding?: BatchReceiptTicket['items'][number],
): Promise<ReceiptResult> {
  const session = sessionSnapshot()
  try {
    if (!session) throw new Error(translate('ui.your_session_has_expired_sign_in_again'))
    const operation = await readOperation(connector + '/operations/' + encodeURIComponent(id), signal)
    const matches = binding ? await matchesBatchBinding(operation, binding, session.profile.principal)
      : operation.requester === session.profile.principal && operation.id === id &&
        operation.plan.kind === 'workspace-archive' && operation.plan.action === ticket.action
    signal.throwIfAborted()
    if (!matches || sessionSnapshot() !== session) throw new Error(translate('workspace_files.invalid_result'))
    return { id, operation }
  } catch (error) {
    return {
      id,
      error: error instanceof ConsoleRequestError && error.status === 404
        ? translate('workspace_files.archive_receipt_missing') : requestErrorMessage(error),
    }
  }
}

async function checkTicket(connector: string, ticket: SubmissionReceiptTicket, signal: AbortSignal) {
  if (!('items' in ticket)) return [await checkReceipt(connector, ticket, ticket.id, signal)]
  const results: ReceiptResult[] = []
  for (let offset = 0; offset < ticket.items.length; offset += 4) {
    signal.throwIfAborted()
    const group = ticket.items.slice(offset, offset + 4)
    results.push(...await Promise.all(group.map((item) => checkReceipt(connector, ticket, item.id, signal, item))))
  }
  return results
}

export function WorkspaceSubmissionReceipts({ connector, scope }: { connector: string; scope: string }) {
  const [tickets, setTickets] = useState<SubmissionReceiptTicket[]>([])
  const [results, setResults] = useState<Record<string, ReceiptResult[]>>({})
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const action = useRef<AbortController>(null)

  useEffect(() => {
    let load: AbortController | undefined
    function refresh(initial = false) {
      load?.abort()
      load = new AbortController()
      const { signal } = load
      const session = sessionSnapshot()
      async function recover() {
        const next = await listSubmissionReceipts(scope, signal) ?? []
        if (signal.aborted || sessionSnapshot() !== session) return
        setTickets(next)
        setResults((previous) => Object.fromEntries(next.filter(({ id }) => previous[id]).map(({ id }) => [id, previous[id]])))
        if (initial) {
          const archives = next.filter((ticket) => !('items' in ticket))
          const statuses = await Promise.all(archives.map(async (ticket) => [ticket.id, await checkTicket(connector, ticket, signal)] as const))
          if (!signal.aborted && sessionSnapshot() === session) setResults((previous) => ({ ...Object.fromEntries(statuses), ...previous }))
        }
      }
      void recover().catch((reason: unknown) => {
        if (!signal.aborted && sessionSnapshot() === session) setError(requestErrorMessage(reason))
      })
    }
    const reload = () => refresh()
    refresh(true)
    document.addEventListener(workspaceReceiptsChanged, reload)
    window.addEventListener('focus', reload)
    const unsubscribe = subscribeSession(() => {
      action.current?.abort()
      action.current = null
      setTickets([])
      setResults({})
      setBusy(false)
      setError('')
      refresh(true)
    })
    return () => {
      document.removeEventListener(workspaceReceiptsChanged, reload)
      window.removeEventListener('focus', reload)
      load?.abort()
      action.current?.abort()
      unsubscribe()
    }
  }, [connector, scope])

  async function check(ticket: SubmissionReceiptTicket, dismiss: boolean) {
    if (action.current) return
    const request = new AbortController()
    action.current = request
    const { signal } = request
    const session = sessionSnapshot()
    setBusy(true)
    setError('')
    try {
      if (dismiss) {
        await forgetSubmissionReceipt(scope, ticket.id, signal)
      } else {
        const found = await checkTicket(connector, ticket, signal)
        if (!signal.aborted && sessionSnapshot() === session) setResults((previous) => ({ ...previous, [ticket.id]: found }))
      }
    } catch (reason) {
      if (!signal.aborted && sessionSnapshot() === session) setError(requestErrorMessage(reason))
    } finally {
      if (action.current === request) action.current = null
      if (!signal.aborted) setBusy(false)
    }
  }

  if (!error && tickets.length === 0) return null
  return <section>
    <h4>{translate('workspace_files.submission_receipts')}</h4>
    {error && <p role="alert">{error}</p>}
    <ul>{tickets.map((ticket) => {
      const rows = results[ticket.id] ?? ('items' in ticket ? ticket.items : [ticket]).map(({ id }): ReceiptResult => ({ id }))
      return <li key={ticket.id}>
        {operationActionLabel('kind' in ticket ? ticket.kind : 'workspace-archive', ticket.action)}
        <ul>{rows.map(({ id, operation, error: itemError }) => <li key={id}>
          <code>{id}</code>{' '}
          {operation && <span role="status">
            {operationStatuses[operation.status] ?? operation.status}
            {operation.receipt && <> · {operationReceiptLabel(operation.plan.kind, operation.receipt.state)}</>}
          </span>}
          {itemError && <span role="status">{itemError}</span>}
        </li>)}</ul>
        <button type="button" disabled={busy} onClick={() => void check(ticket, false)}>{translate('workspace_files.archive_receipts_retry')}</button>{' '}
        <button type="button" disabled={busy} onClick={() => void check(ticket, true)}>{translate('workspace_files.archive_receipt_dismiss')}</button>
      </li>
    })}</ul>
  </section>
}
