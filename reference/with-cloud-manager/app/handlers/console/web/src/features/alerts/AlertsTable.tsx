import { translate } from '@/shared/i18n/runtime'
import type { z } from 'zod'
import type { alertSchema } from './schema'
import { RowAction, StateBadge } from '@/shared/components/RowAction'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { alertTitle, alertResolutionLabel, isSiteIntegrityAlert, monitorFreshnessLabel, protectionScheduleAlertRule, queueAlertSources, siteMalwareAlertLabel } from './labels'
import { kinds } from '@/features/assets/labels'
import { timestamp } from '@/shared/display/time'
import { workloadSourceRule } from './workload-source'
import { isHostThresholdAlert } from './rules/host/labels'
import { podNamespaceThresholdRule } from './rules/pod/labels'
import { containerThresholdAlertRule } from './rules/container/labels'
import { showAlert } from './detail'

type Alert = z.infer<typeof alertSchema>

export function AlertsTable({ items }: { items: readonly Alert[] }) {
  const columns = [translate('ui.trigger_time'), translate('ui.rule'), translate('ui.account_geographical'), translate('ui.object'), translate('ui.status'), translate('ui.details')]
  const rows = items.map((item) => ({
    key: item.id,
    cells: [
      timestamp(item.opened_at), alertTitle(item.rule, item.source_status),
      item.region ? item.account + ' / ' + item.region : item.account,
      queueAlertSources[item.rule] ? translate('ui.operation_queue')
        : item.node_uid || item.workload_uid || item.asset_id || (monitorFreshnessLabel(item.rule) || workloadSourceRule(item.rule) || item.rule === podNamespaceThresholdRule || item.rule === containerThresholdAlertRule || item.rule.startsWith('operation_') || item.rule === 'website_traffic_threshold' || item.rule === 'website_traffic_source_unhealthy' || item.rule === protectionScheduleAlertRule || isHostThresholdAlert(item.rule) || item.rule === 'website_tls_health' || item.rule === 'firewall_scan_detected' || item.rule === 'firewall_scan_correlated' || isSiteIntegrityAlert(item.rule) || siteMalwareAlertLabel(item.rule) ? item.subject_id : kinds[item.resource_kind as keyof typeof kinds] || item.resource_kind),
      <StateBadge status={item.status} label={alertResolutionLabel(item.rule, item.resolution_reason)} />,
      <RowAction onClick={() => showAlert(item.id)}>{translate('ui.view')}</RowAction>,
    ],
  }))
  return <ConsoleTable columns={columns} rows={rows} />
}
