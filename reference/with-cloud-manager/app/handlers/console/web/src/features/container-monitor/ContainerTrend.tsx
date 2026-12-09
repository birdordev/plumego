import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { TimeSeriesChart } from '@/shared/components/TimeSeriesChart'
import { dateTick } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { readContainerHistory } from './api'
import { containerMetrics } from './labels'

export const ranges = {
  '15m': { seconds: 900, label: translate('pod.window_15m') },
  '1h': { seconds: 3600, label: translate('pod.window_1h') },
  '24h': { seconds: 86400, label: translate('pod.window_24h') },
  '7d': { seconds: 604800, label: translate('pod.window_7d') },
}
export type ContainerWindow = keyof typeof ranges
type Measure = keyof typeof containerMetrics

export function ContainerTrend({ path, range, onRange, uid, compose }: {
  path: string; range: ContainerWindow; onRange: (value: ContainerWindow) => void; uid?: string; compose?: string
}) {
  const [measure, setMeasure] = useState<Measure>('cpu_milli')
  const params = new URLSearchParams({ window: range })
  if (uid) params.set('uid', uid)
  if (compose) params.set('compose_project', compose)
  const history = useMonitorRead(path + '/series?' + params, readContainerHistory, range === '7d' ? 90_000 : 35_000)
  const metric = containerMetrics[measure]
  const points = (history?.data?.points ?? []).flatMap((item) => {
    const value = item[measure]
    return value === undefined ? [] : [{ at: item.at, value }]
  })
  return <section className="container-monitor-panel">
    <header className="container-monitor-panel-heading">
      <h2>{translate('pod.trend')}</h2>
      <label>{translate('pod.metric')}<select value={measure} onChange={(event) => {
        const next = event.target.value
        if (Object.hasOwn(containerMetrics, next)) setMeasure(next as Measure)
      }}>
        {Object.entries(containerMetrics).map(([key, entry]) => <option key={key} value={key}>{entry.label}</option>)}
      </select></label>
    </header>
    <div className="container-monitor-toolbar" aria-label={translate('pod.time_window')}>
      {(Object.entries(ranges) as [ContainerWindow, typeof ranges[ContainerWindow]][]).map(([key, entry]) =>
        <button key={key} type="button" aria-pressed={key === range} onClick={() => onRange(key)}>{entry.label}</button>)}
    </div>
    {history?.failed ? <p role="alert">{requestErrorMessage(history.error)}</p> : null}
    {!history ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {history?.data && points.length ? <TimeSeriesChart points={points} step={history.data.step_seconds} seconds={ranges[range].seconds}
      measure={measure === 'memory_bytes' ? 'memory' : measure} format={metric.format} tick={dateTick} pointLabel={translate('pod.chart_point')}
      describe={({ at, value }) => translate('pod.chart_value_remote', dateTick(Date.parse(at)), metric.format(value))} />
      : history?.data ? <p className="container-monitor-empty-trend">{translate('pod.empty_trend')}</p> : null}
  </section>
}
