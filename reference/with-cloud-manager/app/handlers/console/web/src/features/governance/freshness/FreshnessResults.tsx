import { translate, translateRich } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { MetricStrip } from '../../../shared/components/MetricStrip'
import { StateBadge } from '../../../shared/components/RowAction'
import { formatNumber, formatPercent } from '../../../shared/display/number'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import type { FreshnessReport } from './api'
import { siteFreshnessScope } from './api'
import { DispatchOverview, DispatchStateCell } from './DispatchStatus'
import { freshnessStateLabels, freshnessStates, sitePlanLabel } from './labels'

export function FreshnessResults({ report }: { report: FreshnessReport }) {
  const { summary, items } = report
  const site = report.scope === siteFreshnessScope
  return <>
    <section className="panel report-panel" aria-labelledby="freshness-summary-title">
      <header className="report-heading">
        <h2 id="freshness-summary-title">{translate('ui.inventory_freshness_summary')}</h2>
        <p className="hint">{translateRich('ui.inventory_observation_window',
          <time dateTime={report.as_of}>{timestamp(report.as_of)}</time>, formatNumber(report.window_seconds))}</p>
      </header>
      <MetricStrip values={[
        [translate('ui.enable_range'), summary.total],
        ...freshnessStates.map(([state, label]) => [label, summary[state]] as const),
        [translate('ui.recent_completion_rate'), summary.total ? formatPercent(summary.fresh / summary.total) : translate('ui.there_is_no_statistical_scope')],
      ]} />
    </section>
    {report.dispatch_summary && <DispatchOverview summary={report.dispatch_summary} />}
    {items.length ? <ConsoleTable
      columns={[translate('ui.account'), translate('ui.cloud_provider'), site ? translate('ui.site') : translate('ui.region'), translate('ui.resource_type'),
        ...(site ? [translate('ui.cluster_schedule_target_id')] : []),
        translate('ui.freshness'), translate('ui.schedule_status'), site ? translate('ui.last_site_collection') : translate('ui.last_full_inventory'), translate('ui.next_plan')]}
      rows={items.map((item) => ({ key: JSON.stringify([item.account, item.region, item.kind, item.target_id]), cells: [
        item.account, providerName(item.provider), item.region || translate('ui.global'), site ? sitePlanLabel(item.kind) : item.kind,
        ...(site ? [item.target_id] : []),
        <><StateBadge status={item.state} label={freshnessStateLabels.get(item.state)} />
          {item.running && <span className="minor">{translate('ui.inventory_in_progress')}</span>}</>,
        <DispatchStateCell item={item} />,
        item.completed_at ? timestamp(item.completed_at) : undefined, timestamp(item.next_at),
      ] }))} /> : <p>{translate('ui.the_current_filter_does_not_have_an_inventory_range')}</p>}
  </>
}
