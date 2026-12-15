import { useEffect, useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { sessionSnapshot } from '@/features/session/store'
import { readOperation, type LocalOperation } from '../delivery/api'
import { operationActionLabel, operationReceiptLabel, operationStatuses } from '../delivery/labels'
import { forgetArchiveReceipt, listArchiveReceipts, type ArchiveReceiptTicket } from './workspace-archive-receipts'

type ReceiptResult = {
  ticket: ArchiveReceiptTicket
  operation?: LocalOperation
  error?: string
}

async function checkReceipt(connector: string, ticket: ArchiveReceiptTicket, signal: AbortSignal): Promise<ReceiptResult> {
  const session = sessionSnapshot()
  try {
    const operation = await readOperation(connector + '/operations/' + encodeURIComponent(ticket.id), signal)
    if (sessionSnapshot() !== session || operation.requester !== session?.profile.principal || operation.id !== ticket.id ||
      operation.plan.kind !== 'workspace-archive' || operation.plan.action !== ticket.action) {
      throw new Error(translate('workspace_files.invalid_result'))
    }
    return { ticket, operation }
  } catch (error) {
    return {
      ticket,
      error: error instanceof ConsoleRequestError && error.status === 404
        ? translate('workspace_files.archive_receipt_missing') : requestErrorMessage(error),
    }
  }
}

export function WorkspaceArchiveReceipts({ connector, scope }: { connector: string; scope: string }) {
  const [revision, refresh] = useState(0)
  const [results, setResults] = useState<ReceiptResult[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [dismiss, setDismiss] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    async function recover() {
      if (dismiss) await forgetArchiveReceipt(scope, dismiss, signal)
      const tickets = await listArchiveReceipts(scope, signal)
      const next = tickets ? await Promise.all(tickets.map((ticket) => checkReceipt(connector, ticket, signal))) : []
      if (!signal.aborted) setResults(next)
    }
    void recover().catch((reason: unknown) => {
      if (!signal.aborted) setError(requestErrorMessage(reason))
    }).finally(() => {
      if (!signal.aborted) setBusy(false)
    })
    return () => controller.abort()
  }, [connector, scope, revision, dismiss])

  function retry(id = '') {
    setBusy(true)
    setError('')
    setDismiss(id)
    refresh((value) => value + 1)
  }

  if (!error && results.length === 0) return null
  return <section>
    <h4>{translate('workspace_files.archive_receipts')}</h4>
    {error && <p role="alert">{error}</p>}
    <ul>{results.map(({ ticket, operation, error: itemError }) => <li key={ticket.id}>
      {operationActionLabel('workspace-archive', ticket.action)}{' '}
      <code>{ticket.id}</code>{' '}
      {operation && <span role="status">
        {operationStatuses[operation.status] ?? operation.status}
        {operation.receipt && <> · {operationReceiptLabel(operation.plan.kind, operation.receipt.state)}</>}
      </span>}
      {itemError && <span role="status">{itemError}</span>}{' '}
      <button type="button" disabled={busy} onClick={() => retry(ticket.id)}>
        {translate('workspace_files.archive_receipt_dismiss')}
      </button>
    </li>)}</ul>
    <button type="button" disabled={busy} onClick={() => retry()}>{translate('workspace_files.archive_receipts_retry')}</button>
  </section>
}
