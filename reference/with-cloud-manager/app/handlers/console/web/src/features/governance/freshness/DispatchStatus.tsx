import { translate } from '../../../shared/i18n/runtime'
import { MetricStrip } from '../../../shared/components/MetricStrip'
import { timestamp } from '../../../shared/display/time'
import type { DispatchState, FreshnessReport, FreshnessScope } from './api'

const labels = {
  scheduled: translate('ui.not_yet_due'), ready: translate('ui.due_and_awaiting_receipt'), account_busy: translate('ui.same_account_is_in_progress'),
  cooldown: translate('ui.accounts_are_restricted'), leased: translate('ui.received'),
} satisfies Record<DispatchState, string>

export const dispatchOptions = Object.entries(labels)

export function DispatchOverview({ summary }: { summary: NonNullable<FreshnessReport['dispatch_summary']> }) {
  return <section className="panel report-panel" aria-labelledby="dispatch-summary-title">
    <h2 id="dispatch-summary-title">{translate('ui.inventory_scheduling_summary')}</h2>
    <MetricStrip values={[
      [labels.scheduled, summary.scheduled], [labels.ready, summary.ready], [labels.account_busy, summary.account_busy],
      [labels.cooldown, summary.cooldown], [labels.leased, summary.leased],
      [translate('ui.maximum_time_to_receive_the_plan_seconds'), summary.ready ? summary.longest_ready_overdue_seconds : translate('ui.no_waiting_plan')],
    ]} />
  </section>
}

export function DispatchStateCell({ item }: { item: FreshnessScope }) {
  if (!item.dispatch_state) return '—'
  const deadline = item.dispatch_state === 'cooldown' ? item.account_cooldown_until
    : item.dispatch_state === 'account_busy' ? item.account_lease_until
    : item.dispatch_state === 'leased' ? item.schedule_lease_until : undefined
  return <>
    {labels[item.dispatch_state]}
    {deadline && <span className="minor">{translate('ui.governance_dispatch_deadline', timestamp(deadline))}</span>}
  </>
}
