import { useState } from 'react'
import { TimeSeriesChart } from '@/shared/components/TimeSeriesChart'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readSeries, type Series } from './api'
import { dateTick, memory, milli, ratio, throughput } from '@/shared/display/monitoring-values'
import { useMonitorRead } from '@/shared/api/useMonitorRead'

export const windows = {
  '15m': { label: translate('pod.window_15m'), duration: 900 },
  '1h': { label: translate('pod.window_1h'), duration: 3600 },
  '24h': { label: translate('pod.window_24h'), duration: 86400 },
  '7d': { label: translate('pod.window_7d'), duration: 604800 },
}
export type WindowChoice = keyof typeof windows
type Measure = 'cpu' | 'memory' | 'receive' | 'transmit' | 'throttle'
const metricNames: Record<Measure, string> = {
  cpu: translate('pod.cpu'), memory: translate('pod.memory'), receive: translate('pod.receive'),
  transmit: translate('pod.transmit'), throttle: translate('pod.throttle'),
}

export function TrendPanel({ path, range, onRange, external, uid }: {
  path: string; range: WindowChoice; onRange: (range: WindowChoice) => void; external?: boolean; uid?: string
}) {
  const [measure, setMeasure] = useState<Measure>('cpu')
  const options: Measure[] = external ? ['cpu', 'memory', 'receive', 'transmit', 'throttle'] : ['cpu', 'memory']
  const params = new URLSearchParams({ window: range })
  const remote = Boolean(uid || (measure !== 'cpu' && measure !== 'memory'))
  if (remote) params.set('metric', measure)
  if (uid) params.set('pod', uid)
  const history = useMonitorRead(path + '/series?' + params, readSeries, remote ? 60_000 : 30_000)
  return <section className="pod-panel pod-trend">
    <header className="pod-panel-heading">
      <h2>{translate('pod.trend')}</h2>
      <label>{translate('pod.metric')}<select value={measure} onChange={(event) => {
        const next = options.find((choice) => choice === event.target.value)
        if (next) setMeasure(next)
      }}>
        {options.map((choice) => <option key={choice} value={choice}>{metricNames[choice]}</option>)}
      </select></label>
    </header>
    <div className="pod-periods" aria-label={translate('pod.time_window')}>
      {(Object.keys(windows) as WindowChoice[]).map((choice) => <button key={choice} type="button" aria-pressed={range === choice} onClick={() => onRange(choice)}>{windows[choice].label}</button>)}
    </div>
    {history?.failed ? <p role="alert">{requestErrorMessage(history.error)}</p> : null}
    {!history ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {history?.data?.points.length ? <Trend data={history.data} measure={measure} range={range} />
      : history?.data ? <p className="pod-no-series">{translate('pod.empty_trend')}</p> : null}
  </section>
}

function Trend({ data, measure, range }: { data: Series; measure: Measure; range: WindowChoice }) {
  const format = { cpu: milli, memory, receive: throughput, transmit: throughput, throttle: ratio }[measure]
  const points = data.points.map((point) => ({ ...point,
    value: point.value ?? (measure === 'cpu' ? point.cpu_milli : point.memory_bytes),
  }))
  return <TimeSeriesChart points={points} step={data.step_seconds} seconds={windows[range].duration} measure={measure}
    floor={measure === 'throttle' ? 1 : undefined} format={format} tick={dateTick} pointLabel={translate('pod.chart_point')}
    describe={({ at, value, measured }) => measured
      ? translate('pod.chart_value', dateTick(Date.parse(at)), format(value), measured)
      : translate('pod.chart_value_remote', dateTick(Date.parse(at)), format(value))} />
}
