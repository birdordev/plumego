import { request } from '@/features/session/client'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { DetailFields } from '@/shared/components/DetailFields'
import { TimeSeriesChart } from '@/shared/components/TimeSeriesChart'
import { dateTick } from '@/shared/display/monitoring-values'
import { timestamp } from '@/shared/display/time'
import { translate } from '@/shared/i18n/runtime'
import type { HostRestartHistoryFocus } from '@/shared/navigation/host-restart-history'
import { formatHostMetric } from './metrics'
import { hostMetricSeries } from './schema'

const seconds = 3600

function readHistory(path: string, signal: AbortSignal) {
  return request(path, { signal }, hostMetricSeries)
}

export function HostRestartHistoryPanel({ connector, focus }: { connector: string; focus: HostRestartHistoryFocus }) {
  const query = new URLSearchParams({
    resource: focus.resource, entity: focus.service, window: '1h', metric: 'service_restarts', until: focus.until,
  })
  const result = useResourceRead(connector + '/host-metric-history?' + query, readHistory)
  const end = Date.parse(focus.until)
  const start = new Date(end - seconds * 1000).toISOString()
  return <section aria-label={translate('host.restart_history_title')}>
    <h2>{translate('host.restart_history_title')}</h2>
    <DetailFields fields={[
      [translate('host_threshold.host'), <bdi>{focus.resource}</bdi>],
      [translate('host_threshold.restart_service'), <bdi>{focus.service}</bdi>],
      [translate('host_threshold.restart_window_start'), timestamp(start)],
      [translate('host_threshold.restart_window_end'), timestamp(focus.until)],
    ]} />
    {result.state === 'loading' && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {result.state === 'ready' && (result.data.items.length > 0
      ? <TimeSeriesChart points={result.data.items.flatMap((item) => 'value' in item ? [item] : [])}
        seconds={seconds} step={result.data.step_seconds} endAt={end} measure="service_restarts"
        format={(value) => formatHostMetric(value, 'count')} tick={dateTick} pointLabel={translate('pod.chart_point')}
        describe={(point) => translate('pod.chart_value_remote', dateTick(Date.parse(point.at)), formatHostMetric(point.value, 'count'))} />
      : <p>{translate('host.restart_history_empty')}</p>)}
  </section>
}
