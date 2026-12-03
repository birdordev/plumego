import { translate } from '../../../shared/i18n/runtime'
import type { ReactNode } from 'react'
import type { Operation } from '../schema'
import { RowAction, StateBadge } from '../../../shared/components/RowAction'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { actions, operationOutcomeLabel } from '../labels'
import { timestamp } from '../../../shared/display/time'
import { showOperation } from '../detail/open'

const queueIssueReasons: Readonly<Partial<Record<string, string>>> = {
  missing_task: translate('ui.missing_queue_records'),
  expired_task: translate('ui.expire_of_task'),
  dead_letter: translate('ui.mission_to_death'),
  finished_task: translate('ui.mandate_closed'),
  lease_recovery_overdue: translate('ui.over_two_minutes_without_taking_over'),
}

export function OperationsTable({ items, showQueueIssue, showDeadline, renderSelection }: {
  items: readonly Operation[]; showQueueIssue: boolean; showDeadline: boolean; renderSelection?: (item: Operation) => ReactNode
}) {
  const operationColumns = [translate('ui.actions'), translate('ui.resource_id'), translate('ui.status'), translate('ui.created')]
  if (showDeadline) operationColumns.push(translate('ui.operation_approval_deadline'))
  const columns = showQueueIssue ? [translate('ui.queuing_issues'), translate('ui.details'), ...operationColumns] : [...operationColumns, translate('ui.details')]
  if (renderSelection) columns.unshift(translate('ui.selection'))
  const rows = items.map((item) => {
    const detail = <RowAction onClick={() => showOperation(item.id)}>{translate('ui.view')}</RowAction>
    const cells = [
      actions[item.action as keyof typeof actions] || item.action, item.asset_id || translate('ui.to_be_distributed'),
      <StateBadge status={item.status} label={operationOutcomeLabel(item.outcome_reason)} />, timestamp(item.created_at),
    ]
    if (showDeadline) cells.push(item.approval_expires_at ? timestamp(item.approval_expires_at) : translate('ui.operation_approval_no_deadline'))
    const reason = item.queue_issue_reason && (queueIssueReasons[item.queue_issue_reason] ?? item.queue_issue_reason)
    const data = showQueueIssue ? [reason, detail, ...cells] : [...cells, detail]
    return { key: item.id, cells: renderSelection ? [renderSelection(item), ...data] : data }
  })
  return <ConsoleTable columns={columns} rows={rows} />
}
