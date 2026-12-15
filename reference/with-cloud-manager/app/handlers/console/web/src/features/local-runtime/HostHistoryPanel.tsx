import { useState } from 'react'
import { z } from 'zod'
import { request } from '@/features/session/client'
import { time } from '@/shared/api/fields'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { TimeSeriesChart } from '@/shared/components/TimeSeriesChart'
import { dateTick } from '@/shared/display/monitoring-values'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from './api'
import { HostMetricPanel } from './host/HostMetricPanel'

const windows = {
  '1h': { seconds: 3600, label: translate('pod.window_1h') },
  '24h': { seconds: 86400, label: translate('pod.window_24h') },
  '7d': { seconds: 604800, label: translate('pod.window_7d') },
}

const schema = z.object({
  resource: z.string(),
  step_seconds: z.number().int().positive(),
  items: z.array(z.object({
    at: time, cpu_milli: z.number().nonnegative(), memory_bytes: z.number().nonnegative(), samples: z.number().int().positive(),
  })).max(350),
})

function readHistory(path: string, signal: AbortSignal) {
  return request(path, { signal }, schema)
}

const numbers = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 2 })
const cpuText = (value: number) => translate('delivery.host_cpu_unit', numbers.format(value / 1000))
const memoryText = (value: number) => translate('delivery.host_memory_unit', numbers.format(value / (1024 ** 3)))

export function HostHistoryPanel({ connector, resource, openDiagnostics }: {
  connector: string; resource: LocalResource; openDiagnostics?: () => void
}) {
  const [range, setRange] = useState<keyof typeof windows>('1h')
  const query = new URLSearchParams({ resource: resource.id, window: range })
  const state = useMonitorRead(connector + '/host-history?' + query, readHistory, 60_000)
  const history = state?.data
  return <section>
    <div className="row-actions" aria-label={translate('pod.time_window')}>
      {(Object.keys(windows) as Array<keyof typeof windows>).map((key) =>
        <button key={key} type="button" aria-pressed={key === range} onClick={() => setRange(key)}>{windows[key].label}</button>)}
      {openDiagnostics ? <button type="button" onClick={openDiagnostics}>{translate('diagnostics.host_timeline')}</button> : null}
    </div>
    {state?.failed ? <p role="alert">{requestErrorMessage(state.error)}</p> : null}
    {!state ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {history && !history.items.length ? <p>{translate('pod.empty_trend')}</p> : null}
    {history?.items.length ? <>
      <h4>{translate('delivery.host_cpu')}</h4>
      <TimeSeriesChart points={history.items.map((item) => ({ at: item.at, value: item.cpu_milli }))}
        step={history.step_seconds} seconds={windows[range].seconds} measure="cpu_milli" format={cpuText} tick={dateTick}
        pointLabel={translate('pod.chart_point')} describe={(item) => translate('pod.chart_value_remote', dateTick(Date.parse(item.at)), cpuText(item.value))} />
      <h4>{translate('delivery.host_memory')}</h4>
      <TimeSeriesChart points={history.items.map((item) => ({ at: item.at, value: item.memory_bytes }))}
        step={history.step_seconds} seconds={windows[range].seconds} measure="memory" format={memoryText} tick={dateTick}
        pointLabel={translate('pod.chart_point')} describe={(item) => translate('pod.chart_value_remote', dateTick(Date.parse(item.at)), memoryText(item.value))} />
    </> : null}
    {resource.host && <HostMetricPanel connector={connector} resource={resource.id} details={resource.host}
      measuredAt={resource.utilization?.measured_at} window={range} seconds={windows[range].seconds} />}
  </section>
}
