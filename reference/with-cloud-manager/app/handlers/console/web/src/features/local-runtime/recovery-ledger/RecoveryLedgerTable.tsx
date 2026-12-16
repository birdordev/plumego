import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { operationReceiptLabel } from '../delivery/labels'
import { dateText } from '../format'
import { RecoveryTimeline } from './RecoveryTimeline'
import { readRecoveryOperations, type RecoveryEntry } from './api'
import { recoveryBreach, recoveryEntryOutcome, recoveryKindLabel, recoveryOutcomeLabel, recoveryStatusLabel } from './labels'

const milliseconds = new Intl.NumberFormat(consoleLocale, { style: 'unit', unit: 'millisecond' })

export function durationCell(observed?: string, budget?: string) {
  if (budget === undefined) return observed === undefined ? translate('recovery_ledger.unmeasured') : milliseconds.format(BigInt(observed))
  const limit = milliseconds.format(BigInt(budget))
  return observed === undefined ?
    translate('recovery_ledger.target_only', limit) :
    translate('recovery_ledger.measured_value', milliseconds.format(BigInt(observed)), limit)
}

export function resultCell(row: RecoveryEntry) {
  return <>
    <div>{recoveryOutcomeLabel(recoveryBreach(row) ?? recoveryEntryOutcome(row))}</div>
    {row.overdue_as_of && <div role="note">{row.wait_deadline_at ? translate('recovery_ledger.wait_hint') : translate('recovery_ledger.overdue_hint')}</div>}
    {row.reconciliation && <div role="note">{translate('recovery_ledger.reconciliation_hint')}</div>}
    {(!row.budget || !row.measurement) && row.receipt_state && <div>{operationReceiptLabel(row.kind, row.receipt_state)}</div>}
    {row.timeline ? <RecoveryTimeline timeline={row.timeline} authorized={row.write_authorized_at} waitDeadline={row.wait_deadline_at}
      deadline={row.rto_deadline_at} overdueAsOf={row.overdue_as_of} readBack={row.measurement?.read_back_at} /> :
      row.measurement && <time dateTime={row.measurement.read_back_at}>{dateText(row.measurement.read_back_at)}</time>}
  </>
}

export function RecoveryLedgerTable({ target, project, next }: {
  target: string; project: string; next: (cursor: string) => void
}) {
  const result = useResourceRead(target, readRecoveryOperations)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: cursor } = result.data
  return <>
    <ConsoleTable columns={[translate('recovery_ledger.operation'), translate('recovery_ledger.connector'),
      translate('recovery_ledger.kind'), translate('recovery_ledger.target'), translate('ui.status'), translate('pod.created'),
      translate('recovery_ledger.rpo'), translate('recovery_ledger.rto'), translate('recovery_ledger.result')]}
      rows={items.map((row) => ({
        key: JSON.stringify([row.connector, row.id]),
        cells: [
          <a href={workspaceHref(project, 'local-runtime', new URLSearchParams({ connector: row.connector, operation: row.id }).toString())}>
            <bdi>{row.id}</bdi>
          </a>, <bdi>{row.connector}</bdi>, recoveryKindLabel(row.kind), <bdi>{row.target}</bdi>,
          <>{recoveryStatusLabel(row.status)}{row.approved_until &&
            <div>{translate('recovery_ledger.approval_until', dateText(row.approved_until))}</div>}</>,
          <time dateTime={row.created_at}>{dateText(row.created_at)}</time>,
          durationCell(row.measurement?.observed_rpo_ms, row.budget?.max_rpo_ms),
          durationCell(row.measurement?.observed_rto_ms, row.budget?.max_rto_ms),
          resultCell(row),
        ],
      }))} />
    {cursor ? <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
