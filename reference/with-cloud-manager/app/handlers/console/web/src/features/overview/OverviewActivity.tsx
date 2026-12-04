import { translate } from '@/shared/i18n/runtime'
import { showAlert } from '@/features/alerts/detail'
import { alertTitle } from '@/features/alerts/labels'
import { showOperation } from '@/features/operations/detail/open'
import { actions } from '@/features/operations/labels'
import { ActivityPanel } from './ActivityPanel'
import type { WorkspaceLink } from './navigation'
import type { OverviewAlerts, OverviewOperations } from './useOverview'

export function OverviewActivity({ operations, alerts, link, onReload }: {
  operations: OverviewOperations; alerts: OverviewAlerts; link: WorkspaceLink; onReload: () => void
}) {
  const recentOperations = operations.state === 'ready' ? operations.data.items.map((item) => ({
    id: item.id, title: actions[item.action as keyof typeof actions] || item.action,
    subject: item.asset_id || translate('ui.to_be_allocated'), at: item.created_at, status: item.status,
  })) : []
  const activeAlerts = alerts.state === 'ready' ? alerts.data.items.map((item) => ({
    id: item.id, title: alertTitle(item.rule, item.source_status),
    subject: [item.account, item.region, item.node_uid || item.asset_id || item.subject_id].filter(Boolean).join(' / '),
    at: item.opened_at, status: item.status,
  })) : []
  return <div className="overview-panels">
    <ActivityPanel id="recent-operations" title={translate('ui.recent_operations')} icon="activity" empty={translate('ui.no_operational_records_are_available_for_the_current_project')}
      target={link('operations')} items={recentOperations} pending={operations.state === 'loading'}
      error={operations.state === 'error' ? operations.error : undefined} showRecord={(id) => showOperation(id, onReload)} />
    <ActivityPanel id="active-alerts" title={translate('ui.open_alerts')} icon="bell" empty={translate('ui.there_are_no_open_alerts_in_this_project')}
      target={link('alerts', 'status=active')} items={activeAlerts} pending={alerts.state === 'loading'}
      error={alerts.state === 'error' ? alerts.error : undefined} showRecord={(id) => showAlert(id, onReload)} />
  </div>
}
