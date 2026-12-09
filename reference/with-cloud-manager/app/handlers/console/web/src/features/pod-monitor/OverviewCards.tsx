import { translate } from '@/shared/i18n/runtime'
import type { Overview } from './api'
import { sources } from './labels'
import { amount, dateText, memory, milli } from '@/shared/display/monitoring-values'

export function OverviewCards({ data, showUnhealthy }: { data: Overview; showUnhealthy: () => void }) {
  const { scope, usage } = data
  const expected = data.total - data.completed - data.terminating
  return <>
    <div className="pod-source-bar" data-status={scope.source_status}>
      <strong>{sources[scope.source_status]}</strong>
      {scope.observed_at ? <span>{translate('pod.inventory_at', dateText(scope.observed_at))}</span> : null}
      {usage ? <span>{translate('pod.metric_coverage', amount(data.measured), amount(expected))}</span> : <span>{translate('pod.no_metrics')}</span>}
    </div>
    <div className="pod-kpis">
      <article><small>{translate('pod.ready_title')}</small><strong>{translate('pod.fraction', amount(data.ready), amount(expected))}</strong></article>
      <button className="pod-kpi-button" type="button" onClick={showUnhealthy} data-unhealthy={data.unhealthy > 0}>
        <small>{translate('pod.unhealthy_title')}</small><strong>{amount(data.unhealthy)}</strong>
      </button>
      <article><small>{translate('pod.cpu')}</small><strong>{usage ? milli(usage.cpu_milli) : translate('ui.unknown')}</strong></article>
      <article><small>{translate('pod.memory')}</small><strong>{usage ? memory(usage.memory_bytes) : translate('ui.unknown')}</strong></article>
    </div>
  </>
}
