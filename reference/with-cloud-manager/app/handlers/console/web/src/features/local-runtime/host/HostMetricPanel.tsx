import { useState } from 'react'
import { request } from '@/features/session/client'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { DetailFields } from '@/shared/components/DetailFields'
import { TimeSeriesChart } from '@/shared/components/TimeSeriesChart'
import { dateTick } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { formatHostMetric, hostMetricOptions, type HostMetricOption } from './metrics'
import { hostMetricSeries, hostServiceState, type HostDetails, type HostMetricItem } from './schema'

function readMetric(path: string, signal: AbortSignal) {
  return request(path, { signal }, hostMetricSeries)
}

function ServiceHistory({ items }: { items: HostMetricItem[] }) {
  const states = items.flatMap((item) => 'state' in item ? [item] : [])
  return <ConsoleTable columns={[translate('host.observed_at'), translate('ui.status'), translate('host.observations'), translate('host.failed_observations'), translate('host.state_distribution')]}
    rows={states.reverse().map((item) => ({
      key: item.at, cells: [dateTick(Date.parse(item.at)), formatHostMetric(item.state, 'state'), item.samples, item.failed_samples ?? 0,
        item.state_counts ? hostServiceState.options.flatMap((state) => {
          const count = item.state_counts?.[state]
          return count ? [translate('host.state_count', formatHostMetric(state, 'state'), count)] : []
        }).join(' · ') : translate('host.sample_missing')],
    }))} />
}

function HostSeries({ path, option, seconds }: { path: string; option: HostMetricOption; seconds: number }) {
  const state = useMonitorRead(path, readMetric, 60_000)
  const history = state?.data
  return <>
    {state?.failed && <p role="alert">{requestErrorMessage(state.error)}</p>}
    {!state && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {history && history.items.length === 0 && <p>{translate('pod.empty_trend')}</p>}
    {history && option.metric === 'service_restarts' && <p>{translate('host.service_restart_history_hint')}</p>}
    {history && history.items.length > 0 && (option.unit === 'state' ?
      <ServiceHistory items={history.items} /> :
      <TimeSeriesChart points={history.items.flatMap((item) => 'value' in item ? [item] : [])} step={history.step_seconds}
        seconds={seconds} measure={option.metric} format={(value) => formatHostMetric(value, option.unit)} tick={dateTick}
        pointLabel={translate('pod.chart_point')} describe={(point) => translate('pod.chart_value_remote',
          dateTick(Date.parse(point.at)), formatHostMetric(point.value, option.unit))} />
    )}
  </>
}

export function HostMetricPanel({ connector, resource, details, measuredAt, window, seconds }: {
  connector: string; resource: string; details: HostDetails; measuredAt?: string; window: string; seconds: number
}) {
  const options = hostMetricOptions(details)
  const [selected, select] = useState('load_1m')
  const option = options.find((entry) => entry.key === selected) ?? options[0]
  const query = new URLSearchParams({ resource, window, metric: option.metric })
  if (option.entity) query.set('entity', option.entity)
  return <section>
    <h4>{translate('host.details')}</h4>
    <label>{translate('host.metric')}
      <select value={option.key} onChange={(event) => select(event.target.value)}>
        {options.map((entry) => <option key={entry.key} value={entry.key}>{entry.label}</option>)}
      </select>
    </label>
    <DetailFields fields={[
      [translate('host.latest_sample'), formatHostMetric(option.value, option.unit)],
      [translate('host.observed_at'), measuredAt ? dateTick(Date.parse(measuredAt)) : translate('host.sample_missing')],
    ]} />
    <HostSeries key={option.key + ':' + window} path={connector + '/host-metric-history?' + query} option={option} seconds={seconds} />
  </section>
}
