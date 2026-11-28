import { translate } from '../../shared/i18n/runtime'
import type { z } from 'zod'
import type { alertSchema } from './schema'
import { RowAction, StateBadge } from '../../shared/components/RowAction'
import { ConsoleTable } from '../../shared/components/ConsoleTable'
import { alertRules, powerAlertResolutionLabels, queueAlertSources } from './labels'
import { kinds } from '../assets/labels'
import { timestamp } from '../../shared/display/time'
import { showAlert } from './detail'

type Alert = z.infer<typeof alertSchema>

export function AlertsTable({ items }: { items: readonly Alert[] }) {
  const columns = [translate('ui.trigger_time'), translate('ui.rule'), translate('ui.account_geographical'), translate('ui.object'), translate('ui.status'), translate('ui.details')]
  const rows = items.map((item) => ({
    key: item.id,
    cells: [
      timestamp(item.opened_at), alertRules[item.rule as keyof typeof alertRules] || item.rule,
      item.region ? item.account + ' / ' + item.region : item.account,
      queueAlertSources[item.rule] ? translate('ui.operation_queue')
        : item.asset_id || (item.rule.startsWith('operation_') ? item.subject_id : kinds[item.resource_kind as keyof typeof kinds] || item.resource_kind),
      <StateBadge status={item.status} label={item.resolution_reason && powerAlertResolutionLabels[item.resolution_reason]} />,
      <RowAction onClick={() => showAlert(item.id)}>{translate('ui.view')}</RowAction>,
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
