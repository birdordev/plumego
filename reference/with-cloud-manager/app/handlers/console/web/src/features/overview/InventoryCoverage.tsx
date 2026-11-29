import { translate } from '../../shared/i18n/runtime'
import { requestErrorMessage } from '../../shared/api/requests'
import { ConsoleIcon } from '../../shared/components/ConsoleIcon'
import { formatNumber, formatPercent } from '../../shared/display/number'
import { timestamp } from '../../shared/display/time'
import { freshnessStates } from '../governance/freshness/labels'
import type { WorkspaceLink } from './navigation'
import type { OverviewFreshness } from './useOverview'

export function InventoryCoverage({ result, link }: { result: OverviewFreshness; link: WorkspaceLink }) {
  const report = result.state === 'ready' ? result.data : undefined
  const summary = report?.summary
  const coverage = summary?.total ? summary.fresh / summary.total : undefined

  return <section className="overview-coverage" aria-labelledby="coverage-title">
    <div className="overview-heading">
      <h2 id="coverage-title"><ConsoleIcon name="time" />{translate('ui.asset_inventory')}</h2>
      {report && <p className="hint">{(translate('ui.statistics_on') + ' ')}<time dateTime={report.as_of}>{timestamp(report.as_of)}</time>{(' ' + translate('ui.window') + ' ')}{formatNumber(report.window_seconds)}{(' ' + translate('ui.sec'))}</p>}
    </div>
    {result.state === 'loading' && <p className="hint" role="status">{translate('ui.loading_inventory_coverage')}</p>}
    {result.state === 'error' && <p className="overview-error" role="alert">{requestErrorMessage(result.error)}</p>}
    {summary && <>
      <div className="overview-metrics">
        <a {...link('inventory-freshness')}>
          <span>{translate('ui.all_inventory_scopes')}</span><strong>{formatNumber(summary.total)}</strong>
        </a>
        {freshnessStates.map(([state, label]) => (
          <a key={state} data-tone={state} {...link('inventory-freshness', 'state=' + state)}>
            <span>{label}</span><strong>{formatNumber(summary[state])}</strong>
          </a>
        ))}
      </div>
      {coverage !== undefined ? <label className="overview-coverage-track">
        <span className="hint">{(translate('ui.recent_completion_rate') + ' ')}<strong>{formatPercent(coverage)}</strong></span>
        <meter min={0} max={1} value={coverage} />
      </label> : <p className="hint">{translate('ui.the_current_project_does_not_have_a_fully_fledged_inventory_plan')}</p>}
    </>}
  </section>
}
